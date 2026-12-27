// Package doctor is `charly doctor`: what this host lacks (D-STORE-9, D-PROTO-23).
//
// Core calls NewServer in its own process for the copy its binary carries, and cmd/serve starts the same server as a
// process of its own (D-CORE-4, D-PROTO-3).
package doctor

import (
	"github.com/opencharly/sdk"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

type server struct{ *sdk.Meta }

// NewServer is the plugin's method-table server.
func NewServer() pb.CharlyServer {
	d := spec.DescribeOutput{Module: "github.com/opencharly/plugin-doctor"}
	d.Method.Subcommand = map[string][]spec.Word{"doctor": {"run"}}
	return server{sdk.NewMeta(d)}
}

// Run answers the `run` row of the command.
func (server) Run(stream pb.Charly_RunServer) error {
	return sdk.ServeCommandOf(stream, "doctor", run)
}
