// Package provenance checks committed build inputs offline, including in
// shallow clones. The corresponding source revisions live in docs/provenance.md.
package provenance

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/oimiragieo/gotcontext-actions/internal/artifacts"
)

func TestVendoredInputs(t *testing.T) {
	for name, want := range map[string]string{
		"artifacts/artifact.pb.go":    "23d56e4947ad9f12264aff64c0edf6343babcfdde4d1835e5b2f351409621626",
		"runner/hashfiles/index.js":   "78d1e27da228709878ecdccb498ba873e9de832d8436224ecbab4acea3d9ee9b",
		"runner/res/trampoline.js":    "ff4a3f7104aa910a1c6b0cf5e798b6ab87558011f32a4f66ff3f35d0c4742d93",
		"schema/action_schema.json":   "e716689128023b6b247d5f8c79c8d57387004d82d07f15064520be5a129c4c52",
		"schema/workflow_schema.json": "4e5606627a2f3ce4938236d71768fc382780a3ce038bcf801b80d740f05d2a73",
	} {
		t.Run(name, func(t *testing.T) {
			b, err := os.ReadFile("../internal/" + name)
			if err != nil {
				t.Fatal(err)
			}
			// Git can expand LF during Windows checkout.
			b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
			if got := fmt.Sprintf("%x", sha256.Sum256(b)); got != want {
				t.Errorf("updated input %s, verify its provenance before recording a new digest", got)
			}
		})
	}
}

func TestArtifactDescriptorRoundTrip(t *testing.T) {
	file := protodesc.ToFileDescriptorProto(artifacts.File_artifact_proto)
	raw, err := (proto.MarshalOptions{Deterministic: true}).Marshal(file)
	if err != nil {
		t.Fatal(err)
	}
	// Independently computed from the original generated rawDesc byte literal.
	const want = "4338a156ca92e5c3dc333a2239a8a322f548175f0d65154036964f6cf8cc104f"
	if got := fmt.Sprintf("%x", sha256.Sum256(raw)); got != want {
		t.Fatalf("unexpected artifact.proto descriptor digest %s", got)
	}
	var decoded descriptorpb.FileDescriptorProto
	if err := proto.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	rebuilt, err := protodesc.NewFile(&decoded, protoregistry.GlobalFiles)
	if err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(file, protodesc.ToFileDescriptorProto(rebuilt)) {
		t.Fatal("rebuilt artifact.proto descriptor differs")
	}
}
