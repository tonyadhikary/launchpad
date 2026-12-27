package cli

import (
	"strings"
	"testing"

	"github.com/tonyadhikary/launchpad/internal/github"
)

func TestDeleteAsks(t *testing.T) {
	replies := map[string]string{
		"gh api repos/someone/shop":   `{"description":"` + github.Marker + `","archived":false,"default_branch":"main"}`,
		"-X PATCH repos/someone/shop": "{}",
		"get applications ":           `{"items":[]}`,
	}
	archives := func(calls []string) bool { return strings.Contains(strings.Join(calls, "\n"), "PATCH") }
	for _, typed := range []string{"n\n", "\n", ""} {
		out, calls, err := runService(t, replies, typed, "delete", "shop")
		if err != nil || archives(calls) || !strings.Contains(out, "[y/N]") || !strings.Contains(out, "Nothing was changed") {
			t.Errorf("%q: %v, printed %s", typed, err, out)
		}
	}
	if out, calls, err := runService(t, replies, "", "delete", "shop", "--yes"); err != nil || !archives(calls) || strings.Contains(out, "[y/N]") {
		t.Errorf("--yes: %v, printed %s", err, out)
	}
	// Without Docker there is no cluster, and delete does not need one.
	replies["docker version"], replies["/readyz"] = "error: not running", "error: connection refused"
	if out, calls, err := runService(t, replies, "y\n", "delete", "shop"); err != nil || !archives(calls) || !strings.Contains(out, "launchpad up") {
		t.Errorf("without Docker: %v, printed %s", err, out)
	}
	if _, _, err := runService(t, nil, "y\n", "delete"); err == nil {
		t.Error("needs a name")
	}
}
