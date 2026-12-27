package service

import (
	"os"
	"strings"
	"testing"
)

func TestCheckName(t *testing.T) {
	for _, name := range []string{"abc", "payments-api", strings.Repeat("a", 40)} {
		if err := CheckName(name); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, why := range map[string]string{
		"ab": "3 to 40", strings.Repeat("a", 41): "3 to 40", "": "3 to 40",
		"Payments": "lowercase", "-a1": "start with a letter", "a1-": "end with", "1ab": "start with a letter", "a_b": "lowercase",
		"shop-canary": "end with -canary", "shop-running": "end with -running",
		"grafana": "taken", "argocd": "taken", "monitoring": "taken", "launchpad": "taken", "launchpad-state": "taken",
	} {
		if err := CheckName(name); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%q: want %q, got %v", name, why, err)
		}
	}
}

func TestNameRuleMatchesChart(t *testing.T) {
	schema, err := os.ReadFile("../../chart/values.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(schema), `"pattern": "`+namePattern+`"`) {
		t.Errorf("the chart does not use %s", namePattern)
	}
}
