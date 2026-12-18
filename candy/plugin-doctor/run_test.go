package doctor

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
)

// hostStub is the host service the run row reaches: it answers the `call` row for the two apis
// the report uses and records every key it was asked for.
type hostStub struct {
	pb.UnimplementedCharlyServer
	mu    sync.Mutex
	keys  map[string]int
	unmet bool
	reply map[string]json.RawMessage
}

func (h *hostStub) Call(_ context.Context, in *pb.CallInput) (*pb.CallOutput, error) {
	var hdr spec.CallHeader
	if err := json.Unmarshal(in.GetHeaderJson(), &hdr); err != nil {
		return nil, err
	}
	h.mu.Lock()
	h.keys[string(hdr.Key)]++
	h.mu.Unlock()
	if h.unmet {
		return &pb.CallOutput{ErrorJson: []byte(`{"code":"unmet","message":"nothing provides ` + string(hdr.Key) + `"}`)}, nil
	}
	body, err := json.Marshal(map[string]json.RawMessage{"reply": h.reply[string(hdr.Key)]})
	if err != nil {
		return nil, err
	}
	return &pb.CallOutput{Call: body}, nil
}

// startHost serves the stub on a unix socket under a short temp base (a unix socket path holds
// about 107 bytes) and points CHARLY_HOST_SOCKET at it.
func startHost(t *testing.T, stub *hostStub) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "doctor-host-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "h.sock")
	lis, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer()
	pb.RegisterCharlyServer(srv, stub)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	t.Setenv("CHARLY_HOST_SOCKET", path)
}

// runRow drives the plugin's run row over an in-memory connection exactly as core does: the
// first frame carries the header and #RunInput, the answer is chunk frames and an exit frame.
func runRow(t *testing.T, cfg string) (stdout, stderr string, exit int) {
	t.Helper()
	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	pb.RegisterCharlyServer(srv, NewServer())
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	id := strings.Repeat("a", 32)
	hdr := `{"call_id":"` + id + `","key":"subcommand:doctor","project":"sha256:` + strings.Repeat("b", 64) + `","deadline":"1m"}`
	stream, err := pb.NewCharlyClient(conn).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(&pb.TerminalFrame{HeaderJson: []byte(hdr), CallId: id, InputJson: []byte(`{"config":` + cfg + `}`)}); err != nil {
		t.Fatal(err)
	}
	if err := stream.CloseSend(); err != nil {
		t.Fatal(err)
	}
	var out, errOut strings.Builder
	exit = -1
	for {
		frame, rerr := stream.Recv()
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			t.Fatalf("run stream: %v", rerr)
		}
		var arm struct {
			Chunk *struct {
				Stream string `json:"stream"`
				Data   string `json:"data"`
			} `json:"chunk"`
			Exit *struct {
				ExitStatus int `json:"exit_status"`
			} `json:"exit"`
		}
		if err := json.Unmarshal(frame.GetStreamJson(), &arm); err != nil {
			t.Fatalf("decode frame: %v", err)
		}
		if arm.Exit != nil {
			exit = arm.Exit.ExitStatus
		}
		if arm.Chunk != nil {
			data, derr := base64.StdEncoding.DecodeString(arm.Chunk.Data)
			if derr != nil {
				t.Fatal(derr)
			}
			if arm.Chunk.Stream == "stderr" {
				errOut.Write(data)
			} else {
				out.Write(data)
			}
		}
	}
	return out.String(), errOut.String(), exit
}

// TestRunRowStreamsTheJSONReportAndRequestsBothApis — the run row serves `charly doctor --json`
// end to end: the report arrives as stdout chunks that decode as DoctorOutput, the exit frame
// ends the call, and the host saw a request for api:gpu and for api:credential.
func TestRunRowStreamsTheJSONReportAndRequestsBothApis(t *testing.T) {
	stub := &hostStub{keys: map[string]int{}, reply: map[string]json.RawMessage{
		"api:gpu":        json.RawMessage(`{"bool":true}`),
		"api:credential": json.RawMessage(`{"health":{}}`),
	}}
	startHost(t, stub)
	stdout, stderr, exit := runRow(t, `{"json":true}`)
	if exit != 0 || stderr != "" {
		t.Fatalf("exit=%d stderr=%q, want a clean JSON report", exit, stderr)
	}
	var report DoctorOutput
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("stdout is not the DoctorOutput JSON: %v\n%s", err, stdout)
	}
	if report.Hive == nil || report.Hardware == nil {
		t.Fatalf("the full report carries the hive and hardware blocks: %+v", report)
	}
	if !report.Hardware.GPU {
		t.Error("api:gpu answered true for detect-gpu, but the report shows no GPU")
	}
	stub.mu.Lock()
	defer stub.mu.Unlock()
	if stub.keys["api:gpu"] == 0 || stub.keys["api:credential"] == 0 {
		t.Errorf("the report must request api:gpu and api:credential, host saw %v", stub.keys)
	}
}

// TestRunRowRendersWithoutAnApiNothingProvides — a request for a `use:`d api nothing provides is
// answered `unmet` (D-API-2); the report still renders and the call still exits cleanly.
func TestRunRowRendersWithoutAnApiNothingProvides(t *testing.T) {
	stub := &hostStub{keys: map[string]int{}, unmet: true}
	startHost(t, stub)
	stdout, stderr, exit := runRow(t, `{"json":true}`)
	if exit != 0 || stderr != "" {
		t.Fatalf("exit=%d stderr=%q, want the report to render without the unmet apis", exit, stderr)
	}
	var report DoctorOutput
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("stdout is not the DoctorOutput JSON: %v\n%s", err, stdout)
	}
	if report.Hardware == nil || report.Hardware.GPU {
		t.Errorf("with api:gpu unmet the report must show no GPU: %+v", report.Hardware)
	}
}

// TestRunTerminalExitsNonZeroWithTheMessageOnStderr — a failed report ends the call with exit
// status 1 and its message on the stderr stream, never on stdout.
func TestRunTerminalExitsNonZeroWithTheMessageOnStderr(t *testing.T) {
	var sent []map[string]map[string]any
	stream := senderFunc(func(f *pb.TerminalFrame) error {
		var arm map[string]map[string]any
		if err := json.Unmarshal(f.GetStreamJson(), &arm); err != nil {
			return err
		}
		sent = append(sent, arm)
		return nil
	})
	// --packaged on a host with no package manager recognised fails the packaged check.
	savedLook, savedExec := execLookPath, execCommand
	defer func() { execLookPath, execCommand = savedLook, savedExec }()
	execLookPath = func(string) (string, error) { return "", errors.New("not found") }
	if err := runTerminal(context.Background(), stream, nil, DoctorConfig{Packaged: true}); err != nil {
		t.Fatalf("runTerminal: %v", err)
	}
	last := sent[len(sent)-1]
	exit, ok := last["exit"]
	if !ok || exit["exit_status"] != float64(1) {
		t.Fatalf("the last frame must be the exit frame with status 1, got %v", last)
	}
	sawStderr := false
	for _, arm := range sent {
		if c, ok := arm["chunk"]; ok && c["stream"] == "stderr" {
			sawStderr = true
		}
	}
	if !sawStderr {
		t.Errorf("the failure message must travel on the stderr stream: %v", sent)
	}
}

type senderFunc func(*pb.TerminalFrame) error

func (f senderFunc) Send(fr *pb.TerminalFrame) error { return f(fr) }
