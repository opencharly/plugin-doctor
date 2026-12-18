package doctor

import (
	"context"
	"strings"
	"testing"

	pb "github.com/opencharly/spec/proto"
)

// TestNewServerServesNonEmptySchema pins the uniform plugin contract: NewServer's
// Describe reply MUST carry this plugin's own non-empty CUE schema (schema_cue).
// A server that passed a nil schema FS would serve an EMPTY schema ("there is no
// schema-less plugin").
func TestNewServerServesNonEmptySchema(t *testing.T) {
	caps, err := NewServer().Describe(context.Background(), &pb.Empty{})
	if err != nil {
		t.Fatalf("Describe: %v", err)
	}
	if strings.TrimSpace(caps.GetSchemaCue()) == "" {
		t.Fatal("Describe served an EMPTY schema_cue; every plugin MUST ship a non-empty CUE schema")
	}
	if !strings.Contains(caps.GetSchemaCue(), "#DoctorPlugin") {
		t.Fatalf("served schema does not carry #DoctorPlugin:\n%s", caps.GetSchemaCue())
	}
}
