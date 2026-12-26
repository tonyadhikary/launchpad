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

func helm(t *testing.T, sets ...string) (string, error) {
	t.Helper()
	args := []string{"template", "demo-shop", ".", "--namespace", "services"}
	for _, s := range sets {
		args = append(args, "--set-string", s)
	}
	out, err := exec.Command("helm", args...).CombinedOutput()
	return string(out), err
}

func render(t *testing.T) map[string]manifest {
	t.Helper()
	out, err := helm(t, example...)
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
	spec = at(t, render(t)["Deployment"], "spec", "template", "spec")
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

func TestIngressHost(t *testing.T) {
	in := render(t)["Ingress"]
	want(t, "traefik", at(t, in, "spec", "ingressClassName"))
	want(t, "demo-shop.localhost", at(t, in, "spec", "rules", 0, "host"))
	want(t, "demo-shop", at(t, in, "spec", "rules", 0, "http", "paths", 0, "backend", "service", "name"))
}

func TestMonitored(t *testing.T) {
	all := render(t)
	m := all["ServiceMonitor"]
	want(t, "/metrics", at(t, m, "spec", "endpoints", 0, "path"))
	want(t, "15s", at(t, m, "spec", "endpoints", 0, "interval"))
	want(t, at(t, all["Service"], "spec", "ports", 0, "name"), at(t, m, "spec", "endpoints", 0, "port"))
	// The monitor must select exactly this service.
	label := "app.kubernetes.io/name"
	want(t, "demo-shop", at(t, m, "spec", "selector", "matchLabels", label))
	want(t, "demo-shop", at(t, all["Service"], "metadata", "labels", label))
	want(t, "demo-shop", at(t, all["Service"], "spec", "selector", label))
	want(t, "demo-shop", at(t, all["Deployment"], "spec", "template", "metadata", "labels", label))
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
