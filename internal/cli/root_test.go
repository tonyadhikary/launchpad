package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/tonyadhikary/launchpad/internal/run"
)

func TestVersion(t *testing.T) {
	var out bytes.Buffer
	root := NewRoot(&run.Fake{}, strings.NewReader(""), &out)
	root.SetArgs([]string{"--version"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "launchpad version "+Version+"\n" {
		t.Errorf("got %q", got)
	}
}
