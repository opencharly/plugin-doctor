package doctor

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/opencharly/sdk/plugintest"
	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
)

func TestTheRepositorySaysWhatThePluginDescribes(t *testing.T) {
	plugintest.Repository(t, plugintest.Start(t, "./cmd/serve", nil))
}

func TestTheCommandTakesANode(t *testing.T) {
	plugintest.Schema(t, map[string]map[string]bool{"#DoctorArgument": {
		`{}`:                         true,
		`{"node":"web"}`:             true,
		`{"node":"--web"}`:           false,
		`{"node":"web","json":true}`: false,
	}})
}

// core answers what a test gives it, by the store's key and by the identity asked for.
type core struct {
	pb.UnimplementedCharlyServer
	stored, resolved map[string]string
}

func (c core) Get(_ context.Context, in *pb.GetInput) (*pb.GetOutput, error) {
	value, ok := c.stored[string(in.GetGet())]
	if !ok {
		return nil, callerror.Errorf("denied", "%s", in.GetGet())
	}
	return &pb.GetOutput{Get: []byte(value)}, nil
}

func (c core) Project(_ context.Context, in *pb.ProjectInput) (*pb.ProjectOutput, error) {
	value, ok := c.resolved[string(in.GetProject())]
	if !ok {
		return nil, callerror.Errorf("not_found", "no node %s", in.GetProject())
	}
	return &pb.ProjectOutput{Project: []byte(value)}, nil
}

// said is what `charly doctor` prints for its config, or the error it ends with.
func said(t *testing.T, doctor pb.CharlyClient, config, format string) string {
	t.Helper()
	stream, err := doctor.Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("a", 32)
	header := `{"call_id":"` + id + `","key":"subcommand:doctor","project":"sha256:` + strings.Repeat("b", 64) + `","deadline":"1m"}`
	input := `{"directory":"/","format":"` + format + `","config":` + config + `}`
	if err := stream.Send(&pb.TerminalFrame{HeaderJson: []byte(header), CallId: id, InputJson: []byte(input)}); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	for {
		frame, err := stream.Recv()
		if err == io.EOF {
			return out.String()
		}
		if err != nil {
			return out.String() + err.Error()
		}
		var said struct {
			Chunk *struct{ Data string }
		}
		if err := json.Unmarshal(frame.GetStreamJson(), &said); err != nil {
			t.Fatal(err)
		}
		if said.Chunk != nil {
			data, err := base64.StdEncoding.DecodeString(said.Chunk.Data)
			if err != nil {
				t.Fatal(err)
			}
			out.Write(data)
		}
	}
}

func TestDoctorNamesThePackagesThisHostLacks(t *testing.T) {
	doctor := plugintest.Start(t, "./cmd/serve", core{stored: map[string]string{`{"plugin_package":{}}`: `{"plugin_package":{
		"opencharly/plugin-a":{"package":["bash","no-such-package"]},
		"opencharly/plugin-b":{"package":["no-such-package"]},
		"opencharly/plugin-c":{"package":[]},
		"opencharly/plugin-d":{"package":["nor-this"]},
		"opencharly/plugin-e":{"package":["nor-this"]},
		"opencharly/plugin-f":{"package":["nor-this"]}}}`}})
	if got, want := said(t, doctor, `{}`, "text"), "opencharly/plugin-a: this host lacks no-such-package\nopencharly/plugin-b: this host lacks no-such-package\n"+
		"opencharly/plugin-d: this host lacks nor-this\nopencharly/plugin-e: this host lacks nor-this\nopencharly/plugin-f: this host lacks nor-this\nSummary: 3 needed OS packages, 2 missing\n"; got != want {
		t.Errorf("%s\nwant\n%s", got, want)
	}
	if got, want := said(t, doctor, `{}`, "json"), `{"plugin":{"opencharly/plugin-a":{"package":["bash","no-such-package"],"missing":["no-such-package"]},"opencharly/plugin-b":{"package":["no-such-package"],"missing":["no-such-package"]},"opencharly/plugin-c":{"package":[],"missing":[]},"opencharly/plugin-d":{"package":["nor-this"],"missing":["nor-this"]},"opencharly/plugin-e":{"package":["nor-this"],"missing":["nor-this"]},"opencharly/plugin-f":{"package":["nor-this"],"missing":["nor-this"]}}}`+"\n"; got != want {
		t.Errorf("%s\nwant\n%s", got, want)
	}
}

func TestDoctorReportsTheNeedsOfANode(t *testing.T) {
	doctor := plugintest.Start(t, "./cmd/serve", core{
		stored: map[string]string{`{"grant":{"identity":"web"}}`: `{"grant":{
			"item":[{"need":"device: kvm","grant":{},"node":"web"}],
			"unbound":[{"need":"gpu: any","node":"layer-cuda"}],
			"unmet":[{"need":"privilege: rootful","node":"web"}]}}`},
		resolved: map[string]string{`{"identity":"base"}`: `{"kind":"candy","digest":"sha256:` + strings.Repeat("0", 64) + `","value":{"need":{"device":{"kvm":{}}},"use":{"gpu":{"any":{}},"env":{"B":{},"A":{}}}}}`},
	})
	for node, want := range map[string]string{
		"web":  "granted device: kvm (web)\ngoes without gpu: any (layer-cuda)\ncannot grant privilege: rootful (web)\nSummary: 1 granted, 1 uses it goes without, 1 needs this host cannot grant\n",
		"base": "needs device: kvm\nuses env: A\nuses env: B\nuses gpu: any\nSummary: 1 needs, 3 uses\n",
		"none": "no node",
	} {
		if got := said(t, doctor, `{"node":"`+node+`"}`, "text"); !strings.Contains(got, want) {
			t.Errorf("%s: %s\nwant\n%s", node, got, want)
		}
	}
	if got := said(t, doctor, `{"node":"base"}`, "json"); got != `{"need":{"device":{"kvm":{}}},"use":{"env":{"A":{},"B":{}},"gpu":{"any":{}}}}`+"\n" {
		t.Error(got)
	}
}
