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
	return `{"metadata":{"labels":{"app.kubernetes.io/name":"shop","rollouts-pod-template-hash":"h-` + version + `"}},"spec":{"containers":[{"image":"ghcr.io/someone/shop:` + version +
		`"}]},"status":{"containerStatuses":[{"ready":` + ready + `,"state":` + state + `}]}}`
}

// rolloutJSON is a release from one version to another. More is its state.
func rolloutJSON(stable, newest, more string) string {
	set := func(v string) string {
		return `{"kind":"ReplicaSet","metadata":{"labels":{"app.kubernetes.io/name":"shop","rollouts-pod-template-hash":"h-` + v + `"}},"spec":{"template":{"spec":{"containers":[{"image":"ghcr.io/someone/shop:` + v[:len(versionA)] + `"}]}}}}`
	}
	return `{"items":[{"kind":"Rollout","metadata":{"name":"shop","generation":1},"spec":{"template":{"spec":{"containers":[{"image":"ghcr.io/someone/shop:` + newest[:len(versionA)] +
		`"}]}}},"status":{"observedGeneration":"1","stableRS":"h-` + stable + `","currentPodHash":"h-` + newest + `"` + more + `}},` + set(stable) + "," + set(newest) + `]}`
}

func shopAt(version string, pods ...string) map[string]string {
	values := base64.StdEncoding.EncodeToString([]byte("image:\n  tag: " + version + "\n"))
	return map[string]string{
		"launchpad-state/contents/services":           `[{"name":"shop.yaml"}]`,
		"shop/contents/deploy/values.yaml":            `{"sha":"x","content":"` + values + `"}`,
		"kubectl --context k3d-launchpad get pods -n": `{"items":[` + strings.Join(pods, ",") + `]}`,
		"get rollouts": rolloutJSON(version, version, ""),
	}
}

func TestStatusPrints(t *testing.T) {
	good := podJSON(versionA, `{"running":{}}`, "true")
	bad := func(v string) string { return podJSON(v, `{"waiting":{"reason":"CrashLoopBackOff"}}`, "false") }
	for _, tc := range []struct {
		name, version, release string
		pods                   []string
		want                   string
	}{
		{"healthy", versionA, "", []string{good}, "shop   running aaaaaaa   healthy\n"},
		{"never worked", versionA, "", []string{bad(versionA)}, "shop   not running\n       waiting for aaaaaaa: it keeps crashing after it starts\n"},
		{"not applied", versionB, rolloutJSON(versionA, versionA, ""), []string{good}, "shop   running aaaaaaa   healthy\n       waiting for bbbbbbb: Argo CD has not started it yet\n"},
		{"releasing", versionB, rolloutJSON(versionA, versionB, `,"canary":{"weights":{"canary":{"weight":50}}}`), []string{good, podJSON(versionB, `{"running":{}}`, "true")},
			"shop   running aaaaaaa   healthy\n       releasing bbbbbbb: 50% of the traffic\n"},
		{"rejected", versionB, rolloutJSON(versionA, versionB, `,"abort":true`), []string{good, bad(versionB)},
			"shop   running aaaaaaa   healthy\n       rejected bbbbbbb: it keeps crashing after it starts\n"},
		{"rejected settings", versionA, rolloutJSON(versionA, versionA+"new", `,"abort":true,"message":"stopped by hand"`), []string{good},
			"shop   running aaaaaaa   healthy\n       rejected the new settings: stopped by hand\n"},
		{"nothing works", versionB, rolloutJSON(versionA, versionB, `,"abort":true,"message":"stopped by hand"`), []string{bad(versionA)},
			"shop   not running\n       rejected bbbbbbb: stopped by hand\n       it keeps crashing after it starts\n"},
	} {
		replies := shopAt(tc.version, tc.pods...)
		if tc.release != "" {
			replies["get rollouts"] = tc.release
		}
		out, calls, err := runService(t, replies, "", "status")
		if err != nil || out != tc.want {
			t.Errorf("%s: %v, printed:\n%s", tc.name, err, out)
		}
		if strings.Contains(strings.Join(calls, "\n"), "-X P") || strings.Contains(out, goodToken) {
			t.Errorf("%s: changed something or printed the token", tc.name)
		}
	}
}

func TestStatusPrintsHalfUpdated(t *testing.T) {
	replies := shopAt(versionB, podJSON(versionA, `{"running":{}}`, "true"), podJSON(versionB, `{"running":{}}`, "true"))
	replies["get rollouts"] = `error: the server doesn't have a resource type "rollouts"`
	out, _, err := runService(t, replies, "", "status", "shop")
	if err != nil || !strings.HasSuffix(out, "shop   running bbbbbbb   healthy\n       it is replacing the old version\n") || !strings.Contains(out, "launchpad up") {
		t.Errorf("%v, printed:\n%s", err, out)
	}
}

func TestStatusNoServicesPrints(t *testing.T) {
	out, _, err := runService(t, map[string]string{"launchpad-state/contents/services": "[]"}, "", "status")
	if err != nil || !strings.Contains(out, "launchpad new") {
		t.Errorf("%v, printed %s", err, out)
	}
}
