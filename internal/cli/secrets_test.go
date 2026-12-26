package cli

import (
	"bytes"
	"os"
	"strings"
	"testing"

	log "github.com/sirupsen/logrus"
)

func TestDuplicateVariable(t *testing.T) {
	var output bytes.Buffer
	old := log.StandardLogger().Out
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(old) })
	values, err := newSecrets([]string{"color=", "COLOR=blue", "unique=red"})
	if err != nil {
		t.Fatal(err)
	}
	if values["COLOR"] != "blue" || strings.Count(output.String(), "already defined") != 1 {
		t.Fatal("duplicate variable should warn once and keep the last value")
	}
}

func TestPromptReadFailure(t *testing.T) {
	t.Setenv("GCA_PROMPT_TEST", "")
	in, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	previous := os.Stdin
	os.Stdin = in
	t.Cleanup(func() {
		os.Stdin = previous
		_ = in.Close()
	})
	err = runWorkflowCommand(t, "on: push\njobs: {build: {runs-on: linux, steps: [{run: echo}]}}",
		"--cloud=invalid", "--var=GCA_PROMPT_TEST")
	if err == nil || !strings.Contains(err.Error(), "read input for GCA_PROMPT_TEST") {
		t.Fatalf("unexpected prompt outcome: %v", err)
	}
}
