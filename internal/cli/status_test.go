package cli

import (
	"encoding/base64"
	"strings"
	"testing"
)

const (
	versionA = "aaaaaaa1111111111111111111111111111111111"
	versionB = "bbbbbbb2222222222222222222222222222222222"
)

func podJSON(version, state string, ready string) string {
	return `{"metadata":{"labels":{"app.kubernetes.io/name":"shop"}},"spec":{"containers":[{"image":"ghcr.io/someone/shop:` + version +
		`"}]},"status":{"containerStatuses":[{"ready":` + ready + `,"state":` + state + `}]}}`
}

func shopAt(version string, pods ...string) map[string]string {
	values := base64.StdEncoding.EncodeToString([]byte("image:\n  tag: " + version + "\n"))
	return map[string]string{
		"launchpad-state/contents/services":           `[{"name":"shop.yaml"}]`,
		"shop/contents/deploy/values.yaml":            `{"sha":"x","content":"` + values + `"}`,
		"kubectl --context k3d-launchpad get pods -n": `{"items":[` + strings.Join(pods, ",") + `]}`,
	}
}

func TestStatusPrints(t *testing.T) {
	out, calls, err := runService(t, shopAt(versionB,
		podJSON(versionA, `{"running":{}}`, "true"),
		podJSON(versionB, `{"waiting":{"reason":"CrashLoopBackOff"}}`, "false")), "", "status")
	want := "shop   running aaaaaaa   healthy\n       waiting for bbbbbbb: it keeps crashing after it starts\n"
	if err != nil || out != want {
		t.Errorf("%v, printed:\n%s", err, out)
	}
	if strings.Contains(strings.Join(calls, "\n"), "-X P") || strings.Contains(out, goodToken) {
		t.Error("changed something or printed the token")
	}

	out, _, err = runService(t, shopAt(versionA, podJSON(versionA, `{"running":{}}`, "true")), "", "status")
	if err != nil || out != "shop   running aaaaaaa   healthy\n" {
		t.Errorf("%v, printed:\n%s", err, out)
	}
	out, _, err = runService(t, shopAt(versionA, podJSON(versionA, `{"waiting":{"reason":"CrashLoopBackOff"}}`, "false")), "", "status")
	if err != nil || out != "shop   not running\n       waiting for aaaaaaa: it keeps crashing after it starts\n" {
		t.Errorf("%v, printed:\n%s", err, out)
	}
}

func TestStatusPrintsHalfUpdated(t *testing.T) {
	out, _, err := runService(t, shopAt(versionB, podJSON(versionA, `{"running":{}}`, "true"), podJSON(versionB, `{"running":{}}`, "true")), "", "status", "shop")
	if err != nil || out != "shop   running bbbbbbb   healthy\n       not every copy is ready: it is replacing the old version\n" {
		t.Errorf("%v, printed:\n%s", err, out)
	}
}

func TestStatusNoServicesPrints(t *testing.T) {
	out, _, err := runService(t, map[string]string{"launchpad-state/contents/services": "[]"}, "", "status")
	if err != nil || !strings.Contains(out, "launchpad new") {
		t.Errorf("%v, printed %s", err, out)
	}
}
