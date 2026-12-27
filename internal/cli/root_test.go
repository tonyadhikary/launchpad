package cli

import (
	"bytes"
	"os"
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

// The program, the chart and the workflow are released together.
func TestVersionsAgree(t *testing.T) {
	for file, want := range map[string]string{
		"../../chart/Chart.yaml":                             "\nversion: " + Version + "\n",
		"../platform/manifests/services.yaml":                "targetRevision: v" + Version + "\n",
		"../../template/python/.github/workflows/deploy.yml": "service.yml@my-ref # v" + Version + "\n",
	} {
		text, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(strings.ReplaceAll(string(text), "\r\n", "\n"), want) {
			t.Errorf("%s does not contain %q", file, want)
		}
	}
}
