package cli

import (
	"bytes"
	"strings"
	"testing"

	log "github.com/sirupsen/logrus"
)

func TestDuplicateVariable(t *testing.T) {
	var output bytes.Buffer
	old := log.StandardLogger().Out
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(old) })
	values := newSecrets([]string{"color=", "COLOR=blue", "unique=red"})
	if values["COLOR"] != "blue" || strings.Count(output.String(), "already defined") != 1 {
		t.Fatal("duplicate variable should warn once and keep the last value")
	}
}
