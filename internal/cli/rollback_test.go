package cli

import (
	"strings"
	"testing"
)

func TestRollbackPrints(t *testing.T) {
	replies := shopAt(versionA, podJSON(versionA, `{"running":{}}`, "true"))
	replies["graphql"] = `{"data":{"repository":{"object":{"history":{"nodes":[{"file":{"object":{"text":"image:\n  tag: ` + versionA + `"}}}]}}}}}`
	replies["launchpad-state/contents/services/shop.yaml"] = `{"sha":"x","content":"bmFtZTogc2hvcApyZXBvOiBodHRwczovL2dpdGh1Yi5jb20vc29tZW9uZS9zaG9wLmdpdAo="}`
	out, calls, err := runService(t, replies, "", "rollback", "shop")
	if err == nil || !strings.Contains(err.Error(), "no earlier version") || strings.Contains(strings.Join(calls, "\n"), "PUT") {
		t.Errorf("%v, printed %s", err, out)
	}
	if _, _, err := runService(t, nil, "", "rollback"); err == nil {
		t.Error("needs a name")
	}
}
