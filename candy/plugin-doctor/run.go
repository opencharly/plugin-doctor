package doctor

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"

	"github.com/opencharly/sdk"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/transport"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// run.go — the subcommand role's terminal method (D-PROTO-10). The first client frame carries
// the call header and #RunInput; the report streams back as stdout chunks, and the exit frame
// ends the call. A failed report writes its message to stderr and exits non-zero.

// terminalSender is the server half of the run stream.
type terminalSender interface {
	Send(*pb.TerminalFrame) error
}

// Run serves `charly doctor`: it reads #RunInput.config (the DoctorConfig flags), reaches the
// host service for the two apis the report uses, runs the report to the stream, and exits with
// the report's status.
func (*server) Run(stream pb.Charly_RunServer) error {
	call, err := sdk.ReceiveTerminalCall(stream)
	if err != nil {
		return err
	}
	var in struct {
		Config DoctorConfig `json:"config"`
	}
	if err := json.Unmarshal(call.Input(), &in); err != nil {
		return status.Errorf(codes.InvalidArgument, "run: decode #RunInput: %v", err)
	}
	client, conn, err := transport.HostClient()
	if err != nil {
		return status.Errorf(codes.Unavailable, "run: reach the host service: %v", err)
	}
	defer func() { _ = conn.Close() }()
	exec := sdk.NewInProcExecutor(client, string(call.Header().Project))
	return runTerminal(call.Context(), stream, exec, in.Config)
}

// runTerminal runs the report to the stream and ends the call with its exit status.
func runTerminal(ctx context.Context, stream terminalSender, exec *sdk.Executor, cfg DoctorConfig) error {
	code := 0
	if err := runDoctor(ctx, exec, cfg, &chunkWriter{stream: stream, name: "stdout"}); err != nil {
		code = 1
		if _, werr := fmt.Fprintln(&chunkWriter{stream: stream, name: "stderr"}, err); werr != nil {
			return werr
		}
	}
	return sendFrame(stream, map[string]any{"exit": map[string]any{"exit_status": code}})
}

// chunkWriter writes one output stream (stdout or stderr) of the run row as chunk frames.
type chunkWriter struct {
	stream terminalSender
	name   string
}

func (w *chunkWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if err := sendFrame(w.stream, map[string]any{"chunk": map[string]any{
		"stream": w.name,
		"data":   base64.StdEncoding.EncodeToString(p),
	}}); err != nil {
		return 0, err
	}
	return len(p), nil
}

var _ io.Writer = (*chunkWriter)(nil)

// sendFrame sends one #Stream arm on the run stream.
func sendFrame(stream terminalSender, arm map[string]any) error {
	raw, err := json.Marshal(arm)
	if err != nil {
		return err
	}
	return stream.Send(&pb.TerminalFrame{StreamJson: raw})
}
