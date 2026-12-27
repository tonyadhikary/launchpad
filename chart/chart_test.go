// Package chart tests the Helm chart that every service shares.
package chart

import (
	"os/exec"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

type manifest = map[string]any

var example = []string{
	"name=demo-shop",
	"image.repository=ghcr.io/tonyadhikary/demo-shop",
	"image.tag=abc123",
}

// helm renders the chart. Settings after "--set-json" are not text.
func helm(t *testing.T, sets ...string) (string, error) {
	t.Helper()
	args := []string{"template", "demo-shop", ".", "--namespace", "services"}
	kind := "--set-string"
	for _, s := range sets {
		if s == "--set-json" {
			kind = s
			continue
		}
		args = append(args, kind, s)
	}
	out, err := exec.Command("helm", args...).CombinedOutput()
	return string(out), err
}

// render returns every part under "kind" and under "kind/name".
func render(t *testing.T, more ...string) map[string]manifest {
	t.Helper()
	out, err := helm(t, append(slices.Clone(example), more...)...)
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	byKind := map[string]manifest{}
	for _, doc := range strings.Split(out, "\n---") {
		var m manifest
		if err := yaml.Unmarshal([]byte(strings.TrimPrefix(doc, "---")), &m); err != nil {
			t.Fatal(err)
		}
		if kind, ok := m["kind"].(string); ok {
			byKind[kind] = m
			byKind[kind+"/"+at(t, m, "metadata", "name").(string)] = m
		}
	}
	return byKind
}

// at follows map keys and list positions, and fails the test if one is missing.
func at(t *testing.T, value any, path ...any) any {
	t.Helper()
	for i, step := range path {
		switch s := step.(type) {
		case string:
			m, ok := value.(manifest)
			if !ok || m[s] == nil {
				t.Fatalf("nothing at %v", path[:i+1])
			}
			value = m[s]
		case int:
			l, ok := value.([]any)
			if !ok || s >= len(l) {
				t.Fatalf("nothing at %v", path[:i+1])
			}
			value = l[s]
		}
	}
	return value
}

func want(t *testing.T, expected, got any) {
	t.Helper()
	if got != expected {
		t.Errorf("got %v, want %v", got, expected)
	}
}

func pod(t *testing.T) (spec, container any) {
	spec = at(t, render(t)["Rollout"], "spec", "template", "spec")
	return spec, at(t, spec, "containers", 0)
}

func TestRunsAsNonRoot(t *testing.T) {
	spec, c := pod(t)
	want(t, true, at(t, spec, "securityContext", "runAsNonRoot"))
	want(t, false, at(t, c, "securityContext", "allowPrivilegeEscalation"))
	want(t, true, at(t, c, "securityContext", "readOnlyRootFilesystem"))
	want(t, "ALL", at(t, c, "securityContext", "capabilities", "drop", 0))
	want(t, "/tmp", at(t, c, "volumeMounts", 0, "mountPath"))
	want(t, false, at(t, spec, "automountServiceAccountToken"))
}

func TestLimitsPresent(t *testing.T) {
	_, c := pod(t)
	want(t, "50m", at(t, c, "resources", "requests", "cpu"))
	want(t, "64Mi", at(t, c, "resources", "requests", "memory"))
	want(t, "500m", at(t, c, "resources", "limits", "cpu"))
	want(t, "256Mi", at(t, c, "resources", "limits", "memory"))
}

func TestHealthChecks(t *testing.T) {
	_, c := pod(t)
	want(t, 8000.0, at(t, c, "ports", 0, "containerPort"))
	for _, probe := range []string{"readinessProbe", "livenessProbe"} {
		want(t, "/healthz", at(t, c, probe, "httpGet", "path"))
		want(t, at(t, c, "ports", 0, "name"), at(t, c, probe, "httpGet", "port"))
	}
}

func TestStopsGently(t *testing.T) {
	// Traffic takes a moment to move away from a pod that is stopping.
	_, c := pod(t)
	want(t, 5.0, at(t, c, "lifecycle", "preStop", "sleep", "seconds"))
}

func TestAddress(t *testing.T) {
	route := at(t, render(t)["IngressRoute"], "spec")
	want(t, "web", at(t, route, "entryPoints", 0))
	want(t, "Host(`demo-shop.localhost`)", at(t, route, "routes", 0, "match"))
	want(t, "TraefikService", at(t, route, "routes", 0, "services", 0, "kind"))
	want(t, "demo-shop", at(t, route, "routes", 0, "services", 0, "name"))
}

func TestNoOldKinds(t *testing.T) {
	all := render(t)
	for _, kind := range []string{"Deployment", "Ingress", "ServiceMonitor"} {
		if all[kind] != nil {
			t.Errorf("still has a %s", kind)
		}
	}
}

func canary(t *testing.T) any { return at(t, render(t)["Rollout"], "spec", "strategy", "canary") }

func TestTrafficSteps(t *testing.T) {
	c := canary(t)
	steps := at(t, c, "steps").([]any)
	if len(steps) != 4 {
		t.Fatalf("got %d steps", len(steps))
	}
	for i, weight := range []float64{10, 50} {
		want(t, weight, at(t, steps, 2*i, "setWeight"))
		check := at(t, steps, 2*i+1, "analysis")
		want(t, "demo-shop", at(t, check, "templates", 0, "templateName"))
		want(t, "hash", at(t, check, "args", 0, "name"))
		want(t, "Latest", at(t, check, "args", 0, "valueFrom", "podTemplateHashValue"))
	}
	want(t, "demo-shop", at(t, c, "stableService"))
	want(t, "demo-shop-canary", at(t, c, "canaryService"))
	want(t, "demo-shop", at(t, c, "trafficRouting", "traefik", "weightedTraefikServiceName"))
	want(t, "stable", at(t, c, "stableMetadata", "labels", "role"))
	want(t, "canary", at(t, c, "canaryMetadata", "labels", "role"))
}

// Argo Rollouts offers two shortcuts that would let a bad version through.
func TestNoShortcuts(t *testing.T) {
	spec := at(t, render(t)["Rollout"], "spec").(manifest)
	for name, why := range map[string]string{
		"rollbackWindow":        "it skips the checks for any older version, also for one that was undone",
		"progressDeadlineAbort": "after a rejected release it can wait forever",
	} {
		if spec[name] != nil {
			t.Errorf("uses %s, but %s", name, why)
		}
	}
}

// Someone who accepts a slower version raises the limit. That must start the
// release again, and only a change to the copies does.
func TestNewLimitStartsRelease(t *testing.T) {
	copies := func(sets ...string) string {
		text, err := yaml.Marshal(at(t, render(t, sets...)["Rollout"], "spec", "template"))
		if err != nil {
			t.Fatal(err)
		}
		return string(text)
	}
	for _, change := range []string{"release.maxSeconds=1", "release.maxFailures=0.1"} {
		if copies() == copies("--set-json", change) {
			t.Errorf("%s changes nothing", change)
		}
	}
}

// Argo Rollouts refuses a Rollout whose checks do not exist yet.
func TestChecksComeFirst(t *testing.T) {
	all := render(t)
	for _, name := range []string{"demo-shop", "demo-shop-running"} {
		want(t, "-1", at(t, all["AnalysisTemplate/"+name], "metadata", "annotations", "argocd.argoproj.io/sync-wave"))
	}
}

// Argo Rollouts sets the weights. If Git named them, Argo CD would undo that.
func TestWeightIsLeftToRollouts(t *testing.T) {
	services := at(t, render(t)["TraefikService"], "spec", "weighted", "services").([]any)
	if len(services) != 2 {
		t.Fatalf("got %v", services)
	}
	for i, name := range []string{"demo-shop", "demo-shop-canary"} {
		want(t, name, at(t, services, i, "name"))
		if services[i].(manifest)["weight"] != nil {
			t.Error("names a weight")
		}
	}
}

func TestMonitored(t *testing.T) {
	all := render(t)
	m := at(t, all["PodMonitor"], "spec")
	end := at(t, m, "podMetricsEndpoints", 0)
	want(t, "/metrics", at(t, end, "path"))
	want(t, "5s", at(t, end, "interval"))
	want(t, at(t, all["Rollout"], "spec", "template", "spec", "containers", 0, "ports", 0, "name"), at(t, end, "port"))
	// Exactly the copies of this service, and each once.
	label := "app.kubernetes.io/name"
	want(t, "demo-shop", at(t, m, "selector", "matchLabels", label))
	want(t, "demo-shop", at(t, all["Rollout"], "spec", "template", "metadata", "labels", label))
	// The labels that the checks, the alerts and the dashboard use.
	want(t, "service", at(t, end, "relabelings", 0, "targetLabel"))
	want(t, "demo-shop", at(t, end, "relabelings", 0, "replacement"))
	want(t, "rollouts-pod-template-hash", at(t, m, "podTargetLabels", 0))
	want(t, "role", at(t, m, "podTargetLabels", 1))
}

func TestServices(t *testing.T) {
	all := render(t)
	for _, name := range []string{"demo-shop", "demo-shop-canary"} {
		s := all["Service/"+name]
		want(t, "demo-shop", at(t, s, "spec", "selector", "app.kubernetes.io/name"))
		want(t, "http", at(t, s, "spec", "ports", 0, "targetPort"))
	}
}

func TestReleaseSettings(t *testing.T) {
	for _, bad := range []string{
		`release.maxFailures=1`, `release.maxFailures=0`, `release.maxFailures="0.1"`, `release.maxSeconds=0`,
		`release.maxSeconds=0.8`, `release.maxSeconds=5`, // the measurements only know some limits, up to 2.5
		`release.startSeconds=5`, `release.other=1`, `probePaths=["/a b"]`, `probePaths=["/{{x}}"]`,
	} {
		if _, err := helm(t, append(slices.Clone(example), "--set-json", bad)...); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	notes := at(t, render(t, "--set-json", "release.maxFailures=0.1")["Rollout"], "metadata", "annotations")
	want(t, "0.1", at(t, notes, "launchpad-max-failures"))
	want(t, "0.5", at(t, notes, "launchpad-max-seconds"))
	// Asks Argo Rollouts to tell Alertmanager. The names are in rollouts-values.yaml.
	if _, there := notes.(manifest)["notifications.argoproj.io/subscribe.on-undone.alertmanager"]; !there {
		t.Error("nobody hears about an undone release")
	}
}

func TestVersionPassed(t *testing.T) {
	_, c := pod(t)
	want(t, "ghcr.io/tonyadhikary/demo-shop:abc123", at(t, c, "image"))
	want(t, "APP_VERSION", at(t, c, "env", 0, "name"))
	want(t, "abc123", at(t, c, "env", 0, "value"))
}

func TestNumericVersionStaysText(t *testing.T) {
	// A commit ID made of digits, or one like 12e4567, must not become a number.
	out, err := helm(t, append(slices.Clone(example[:2]), "image.tag=1234567")...)
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if !strings.Contains(out, `value: "1234567"`) {
		t.Error("the version is not quoted")
	}
}

func TestPullSecret(t *testing.T) {
	spec, _ := pod(t)
	want(t, "ghcr", at(t, spec, "imagePullSecrets", 0, "name"))
}

func TestRejectsBadValues(t *testing.T) {
	cases := map[string][]string{
		"image.tag": example[:2],
		"name":      {"name=Bad_Name", example[1], example[2]},
	}
	for field, sets := range cases {
		out, err := helm(t, sets...)
		if err == nil {
			t.Errorf("accepted a bad %s", field)
		} else if !strings.Contains(out, field[strings.LastIndex(field, ".")+1:]) {
			t.Errorf("the message does not name %s: %s", field, out)
		}
	}
}
