// Package doctor is the charly plugin OWNING the `charly doctor` command — the
// host-dependency-status surface. The plugin owns the command end to end: the flag grammar
// (--json, --packaged), the entire check list and group orchestration, the pass/warn/fail
// verdicts, the human and JSON report formatting, the exit code, and the host operations it runs
// itself (binary probes via exec.LookPath / exec.Command, file reads via os.Stat / os.ReadFile).
// The install-hint, device-description and distro tables are this plugin's own embed
// (data.go/data.yml).
//
// A plugin serves the ONE Charly service (spec/proto): NewServer returns the server half — its
// describe row carries subcommand:doctor and this plugin's self-contained CUE schema — and Run
// serves the subcommand role's terminal method (run.go). CliMain is the command-mode entrypoint;
// cmd/serve hands both to sdk.Main.
//
// The two host facts only another plugin knows — the GPU/VFIO probes and the credential-store
// health — are the apis api:gpu and api:credential, which the candy lists under `use:` (D-CAP-5).
// Core relays a request for one to its owner; a request for an api nothing provides is answered
// `unmet` (D-API-2), and the report renders without that section. CliMain has no host service, so
// it renders the same report without those two sections.
package doctor

import (
	"context"
	"embed"
	"fmt"
	"os"

	"github.com/opencharly/sdk"
	pb "github.com/opencharly/spec/proto"
)

//go:embed schema/*.cue
var schemaFS embed.FS

// NewServer returns the plugin's Charly service: the shared describe half advertising
// subcommand:doctor plus this plugin's self-contained CUE schema (schema/doctor.cue).
func NewServer() pb.CharlyServer {
	return &server{Meta: sdk.NewMeta(
		[]sdk.ProvidedCapability{{Class: "subcommand", Word: "doctor", InputDef: "#DoctorConfig"}},
		schemaFS)}
}

// server embeds the shared describe half; the doctor command itself runs through Run (the
// subcommand role's terminal stream) and CliMain (the command-mode lane).
type server struct{ *sdk.Meta }

// Shutdown answers the control row: the report keeps no background work, so there is nothing to
// drain.
func (*server) Shutdown(context.Context, *pb.Empty) (*pb.Empty, error) {
	return &pb.Empty{}, nil
}

// CliMain is the plugin's command-mode entrypoint (`charly doctor …` when core runs the binary
// as a CLI): the report goes to stdout and a failure to stderr.
func CliMain(args []string) int {
	if err := runDoctorCLI(context.Background(), nil, args, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}
