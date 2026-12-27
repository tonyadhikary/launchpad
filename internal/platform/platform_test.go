package platform

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tonyadhikary/launchpad/internal/run"
)

const healthyApp = `{"status":{"sync":{"status":"Synced"},"health":{"status":"Healthy"}}}`

func line(c run.Cmd) string { return strings.Join(append([]string{c.Name}, c.Args...), " ") }

// inCluster answers like a cluster. Keys are parts of a command line.
func inCluster(replies map[string]string) *run.Fake {
	return &run.Fake{Reply: func(c run.Cmd) (string, error) {
		for part, out := range replies {
			if strings.Contains(line(c), part) {
				if text, isErr := strings.CutPrefix(out, "error: "); isErr {
					return "", errors.New(text)
				}
				return out, nil
			}
		}
		return "", nil
	}}
}

func find(f *run.Fake, part string) (int, run.Cmd) {
	for i, c := range f.Calls {
		if strings.Contains(line(c), part) {
			return i, c
		}
	}
	return -1, run.Cmd{}
}

func quick(t *testing.T) {
	t.Helper()
	oldEvery, oldLimit := pollEvery, listLimit
	pollEvery, listLimit = time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { pollEvery, listLimit = oldEvery, oldLimit })
}

func TestInstallArgoCDArgs(t *testing.T) {
	f := inCluster(map[string]string{"helm status": "error: release: not found"})
	if err := (Platform{Run: f}).InstallArgoCD(context.Background()); err != nil {
		t.Fatal(err)
	}
	i, c := find(f, "helm upgrade --install argocd argo-cd")
	if i < 0 {
		t.Fatal("did not install")
	}
	for _, want := range []string{"--version 10.20.14", "--kube-context k3d-launchpad", "--timeout 10m", "--namespace argocd", "--values -"} {
		if !strings.Contains(line(c), want) {
			t.Errorf("install lacks %q", want)
		}
	}
	if c.Timeout <= 10*time.Minute {
		t.Errorf("our limit of %v would cut Helm off before its own limit", c.Timeout)
	}
	if !strings.Contains(c.Stdin, "argocd.localhost") {
		t.Error("the Argo CD settings were not passed")
	}
	if i, _ := find(f, "helm uninstall"); i >= 0 {
		t.Error("uninstalled although nothing was wrong")
	}
}

func TestInstallArgoCDRecovers(t *testing.T) {
	for _, status := range []string{"pending-install", "pending-upgrade", "uninstalling"} {
		t.Run(status, func(t *testing.T) {
			f := inCluster(map[string]string{"helm status": `{"info":{"status":"` + status + `"}}`})
			if err := (Platform{Run: f}).InstallArgoCD(context.Background()); err != nil {
				t.Fatal(err)
			}
			removed, _ := find(f, "helm uninstall argocd")
			installed, _ := find(f, "helm upgrade --install")
			if removed < 0 || installed < removed {
				t.Errorf("uninstall was call %d, install was call %d", removed, installed)
			}
		})
	}
}

func TestInstallArgoCDStopsWhenClusterUnreachable(t *testing.T) {
	f := inCluster(map[string]string{"helm status": "error: connection refused"})
	if err := (Platform{Run: f}).InstallArgoCD(context.Background()); err == nil {
		t.Error("expected an error")
	}
	if i, _ := find(f, "helm upgrade"); i >= 0 {
		t.Error("installed without knowing the state")
	}
}

func TestEveryCallNamesContext(t *testing.T) {
	quick(t)
	f := inCluster(map[string]string{"helm status": `{"info":{"status":"deployed"}}`, "get application": healthyApp})
	p := Platform{Run: f}
	if err := errors.Join(p.InstallArgoCD(context.Background()), p.InstallRollouts(context.Background()), p.InstallMonitoring(context.Background())); err != nil {
		t.Fatal(err)
	}
	for _, c := range f.Calls {
		if !strings.Contains(line(c), "context k3d-launchpad") {
			t.Errorf("no context in %q", line(c))
		}
	}
}

func TestInstallMonitoringOrder(t *testing.T) {
	quick(t)
	f := inCluster(map[string]string{"get application": healthyApp})
	if err := (Platform{Run: f}).InstallMonitoring(context.Background()); err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, c := range f.Calls {
		if !strings.Contains(line(c), "apply") {
			continue
		}
		for _, kind := range []string{"grafana-admin", "launchpad-services", "kube-prometheus-stack"} {
			// The settings of the monitoring chart name the Secret too.
			if strings.Contains(c.Stdin, kind) {
				kinds = append(kinds, kind)
				break
			}
		}
	}
	if len(kinds) != 3 || kinds[0] != "grafana-admin" || kinds[1] != "launchpad-services" {
		t.Errorf("applied in the wrong order: %v", kinds)
	}
}

func TestGrafanaPassword(t *testing.T) {
	quick(t)
	password := func(existing string) string {
		f := inCluster(map[string]string{"get secret grafana-admin": existing, "get application": healthyApp})
		if err := (Platform{Run: f}).InstallMonitoring(context.Background()); err != nil {
			t.Fatal(err)
		}
		for _, c := range f.Calls {
			var list struct {
				Items []struct{ StringData map[string]string }
			}
			if json.Unmarshal([]byte(c.Stdin), &list) != nil {
				continue
			}
			for _, item := range list.Items {
				if p := item.StringData["admin-password"]; p != "" {
					if strings.Contains(line(c), p) {
						t.Error("the password is in the arguments")
					}
					return p
				}
			}
		}
		return ""
	}
	first, second := password(""), password("")
	if len(first) != 32 || first == second {
		t.Errorf("passwords must be 32 random characters, got lengths %d and %d", len(first), len(second))
	}
	if password("secret/grafana-admin\n") != "" {
		t.Error("replaced an existing password")
	}
}

func TestWaitForAppTimeout(t *testing.T) {
	quick(t)
	f := inCluster(map[string]string{"get application": `{"status":{"sync":{"status":"Synced"},"health":{"status":"Degraded","message":"pod keeps crashing"}}}`})
	err := (Platform{Run: f}).WaitForApp(context.Background(), "monitoring", 20*time.Millisecond)
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, want := range []string{"monitoring", "Degraded", "pod keeps crashing"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q: %v", want, err)
		}
	}
}

func TestWaitForAppNeedsSyncedAndHealthy(t *testing.T) {
	quick(t)
	answers := []string{
		`{}`,
		`{"status":{"sync":{"status":"OutOfSync"},"health":{"status":"Healthy"}}}`,
		`{"status":{"sync":{"status":"Synced"},"health":{"status":"Progressing"}}}`,
		// Argo CD removes the request once it has looked again. Until then the status is old.
		`{"metadata":{"annotations":{"argocd.argoproj.io/refresh":"normal"}},` + healthyApp[1:],
		healthyApp,
	}
	f := &run.Fake{}
	f.Reply = func(run.Cmd) (string, error) { return answers[min(len(f.Calls), len(answers))-1], nil }
	if err := (Platform{Run: f}).WaitForApp(context.Background(), "x", 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if len(f.Calls) != len(answers) {
		t.Errorf("stopped after %d answers, want %d", len(f.Calls), len(answers))
	}
}

// These settings are easy to lose and nothing fails loudly without them.
func TestManifestsKeepImportantSettings(t *testing.T) {
	for _, tc := range []struct{ name, manifest, want, why string }{
		{"monitoring", monitoringApp, "org_role: Viewer", "people without a login must not change Grafana"},
		{"monitoring", monitoringApp, "serviceMonitorSelectorNilUsesHelmValues: false", "Prometheus would ignore the services"},
		{"monitoring", monitoringApp, "podMonitorSelectorNilUsesHelmValues: false", "Prometheus would ignore the services"},
		{"services", servicesList, "PruneLast=true", "a service would lose its address for a moment when the chart changes"},
		{"rollouts", rolloutsValues, "keepCRDs: true", "removing Argo Rollouts would remove every service"},
		{"services", servicesList, "selfHeal: true", "changes made in the cluster would stay"},
		{"services", servicesList, "prune: true", "removed parts would keep running"},
	} {
		if !strings.Contains(tc.manifest, tc.want) {
			t.Errorf("%s lacks %q: %s", tc.name, tc.want, tc.why)
		}
	}
}

func TestDashboardUsesMetricsThatServicesHave(t *testing.T) {
	known := []string{"http_requests_total", "http_request_duration_seconds_bucket", "app_info"}
	used := regexp.MustCompile(`([a-z_]+)\{`).FindAllStringSubmatch(dashboard, -1)
	seen := map[string]bool{}
	for _, m := range used {
		seen[m[1]] = true
		if !slices.Contains(known, m[1]) {
			t.Errorf("services do not have the metric %s", m[1])
		}
	}
	if len(seen) != len(known) {
		t.Errorf("found only %v", seen)
	}
}

func TestDashboardIsValid(t *testing.T) {
	var d struct {
		UID        string
		Panels     []struct{ Title string }
		Templating struct {
			List []struct{ Name string }
		}
	}
	if err := json.Unmarshal([]byte(dashboard), &d); err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, p := range d.Panels {
		titles = append(titles, p.Title)
	}
	want := []string{"Requests per second", "Failed requests", "Response time, 95th percentile", "Running version", "Requests by version", "Release progress"}
	if d.UID != "launchpad-services" || !slices.Equal(titles, want) {
		t.Errorf("uid %q, panels %q", d.UID, titles)
	}
	if len(d.Templating.List) != 1 || d.Templating.List[0].Name != "service" {
		t.Errorf("pickers: %+v", d.Templating.List)
	}
}
