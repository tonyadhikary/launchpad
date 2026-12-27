package chart

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

// check finds one of the checks of a release.
func check(t *testing.T, all map[string]manifest, template, name string) manifest {
	t.Helper()
	for _, m := range at(t, all["AnalysisTemplate/"+template], "spec", "metrics").([]any) {
		if at(t, m, "name") == name {
			return m.(manifest)
		}
	}
	t.Fatalf("%s has no check %s", template, name)
	return nil
}

func query(t *testing.T, all map[string]manifest, template, name string) string {
	return at(t, check(t, all, template, name), "provider", "prometheus", "query").(string)
}

func TestChecks(t *testing.T) {
	all := render(t)
	for _, tc := range []struct {
		template, name, condition, first string
		count                            any
	}{
		{"demo-shop", "failures", "result[0] <= 0.05", "15s", 4.0},
		{"demo-shop", "slowness", "result[0] <= 0.5", "15s", 4.0},
		{"demo-shop", "page", "result[0] <= 0.05", "15s", 4.0},
		{"demo-shop-running", "answering", "result[0] >= 1", "60s", nil},
		{"demo-shop-running", "running", "result[0] >= 1", "60s", nil}, // until the release ends
	} {
		c := check(t, all, tc.template, tc.name)
		want(t, tc.condition, at(t, c, "successCondition"))
		want(t, tc.first, at(t, c, "initialDelay"))
		want(t, "15s", at(t, c, "interval"))
		want(t, tc.count, c["count"])
		want(t, 1.0, at(t, c, "failureLimit")) // the second failure undoes the release
		if at(t, c, "consecutiveErrorLimit").(float64) < 10000 {
			t.Errorf("%s: missing measurements would undo a release", tc.name)
		}
		if q := query(t, all, tc.template, tc.name); !strings.Contains(q, "{{args.hash}}") {
			t.Errorf("%s does not measure the new version alone: %s", tc.name, q)
		}
	}
	beside := at(t, canary(t), "analysis")
	want(t, "demo-shop-running", at(t, beside, "templates", 0, "templateName"))
	want(t, "Latest", at(t, beside, "args", 0, "valueFrom", "podTemplateHashValue"))
	want(t, "Stable", at(t, beside, "args", 1, "valueFrom", "podTemplateHashValue"))
}

func TestLimitsComeFromSettings(t *testing.T) {
	all := render(t, "--set-json", "release.maxFailures=0.2", "release.maxSeconds=2.5", "release.startSeconds=90")
	want(t, "result[0] <= 0.2", at(t, check(t, all, "demo-shop", "failures"), "successCondition"))
	want(t, "result[0] <= 0.2", at(t, check(t, all, "demo-shop", "page"), "successCondition"))
	want(t, "result[0] <= 2.5", at(t, check(t, all, "demo-shop", "slowness"), "successCondition"))
	want(t, "90s", at(t, check(t, all, "demo-shop-running", "running"), "initialDelay"))
}

func TestHelpersNeverJudge(t *testing.T) {
	all := render(t)
	var helpers []string
	for _, d := range at(t, all["AnalysisTemplate/demo-shop-running"], "spec", "dryRun").([]any) {
		helpers = append(helpers, at(t, d, "metricName").(string))
	}
	slices.Sort(helpers)
	if !slices.Equal(helpers, []string{"old-version", "traffic"}) {
		t.Errorf("only watched: %v", helpers)
	}
	if at(t, all["AnalysisTemplate/demo-shop"], "spec").(manifest)["dryRun"] != nil {
		t.Error("the main checks are only watched")
	}
	old := check(t, all, "demo-shop-running", "old-version")
	if url := at(t, old, "provider", "web", "url").(string); !strings.Contains(url, "{{args.old}}") || !strings.Contains(url, "app_info") {
		t.Errorf("asks %s", url)
	}
}

func TestTraffic(t *testing.T) {
	all := render(t, "--set-json", `probePaths=["/","/items?q=$(id)'\"x"]`)
	c := check(t, all, "demo-shop-running", "traffic")
	// A failing helper must not stop asking.
	if at(t, c, "failureLimit").(float64) < 10000 {
		t.Error("stops after a few failures")
	}
	want(t, nil, c["count"])
	spec := at(t, c, "provider", "job", "spec", "template", "spec")
	want(t, true, at(t, spec, "securityContext", "runAsNonRoot"))
	want(t, false, at(t, spec, "automountServiceAccountToken"))
	box := at(t, spec, "containers", 0)
	want(t, "32Mi", at(t, box, "resources", "limits", "memory"))
	if !strings.Contains(at(t, box, "image").(string), "@sha256:") {
		t.Error("the image is not pinned")
	}
	args := at(t, box, "args").([]any)
	if n := len(args); n < 3 || args[n-2] != "/" || args[n-1] != `/items?q=$(id)'"x` {
		t.Fatalf("paths are not arguments of their own: %v", args)
	}
	script := at(t, box, "command").([]any)[2].(string)
	if !strings.Contains(script, "http://demo-shop-canary") || strings.Contains(script, "-X") || strings.Contains(script, "-d ") {
		t.Errorf("runs %s", script)
	}
}

// Prometheus itself answers the queries, with made-up numbers.
const queryTests = `
rule_files: [rules.yaml]
evaluation_interval: 5s
tests:
  - name: 40 of 100 fail, and the old version is fine
    interval: 5s
    input_series:
      - {series: 'http_requests_total{service="demo-shop",rollouts_pod_template_hash="new",status="200"}', values: "0+6x20"}
      - {series: 'http_requests_total{service="demo-shop",rollouts_pod_template_hash="new",status="500"}', values: "0+4x20"}
      - {series: 'http_requests_total{service="demo-shop",rollouts_pod_template_hash="old",status="200"}', values: "0+900x20"}
    promql_expr_test:
      - {expr: "failures", eval_time: 1m, exp_samples: [{labels: failures, value: 0.4}]}
  - name: nothing fails, and it is slow
    interval: 5s
    input_series:
      - {series: 'http_requests_total{service="demo-shop",rollouts_pod_template_hash="new",status="200"}', values: "0+6x20"}
      - {series: 'http_request_duration_seconds_bucket{service="demo-shop",rollouts_pod_template_hash="new",le="0.5"}', values: "0x20"}
      - {series: 'http_request_duration_seconds_bucket{service="demo-shop",rollouts_pod_template_hash="new",le="1"}', values: "0+6x20"}
      - {series: 'http_request_duration_seconds_bucket{service="demo-shop",rollouts_pod_template_hash="new",le="+Inf"}', values: "0+6x20"}
    promql_expr_test:
      - {expr: "failures", eval_time: 1m, exp_samples: [{labels: failures, value: 0}]}
      - {expr: "slowness", eval_time: 1m, exp_samples: [{labels: slowness, value: 0.975}]}
  - name: nobody asked anything
    interval: 5s
    input_series:
      - {series: 'http_requests_total{service="demo-shop",rollouts_pod_template_hash="new",status="200"}', values: "0x20"}
      - {series: 'http_request_duration_seconds_bucket{service="demo-shop",rollouts_pod_template_hash="new",le="0.5"}', values: "0x20"}
      - {series: 'http_request_duration_seconds_bucket{service="demo-shop",rollouts_pod_template_hash="new",le="+Inf"}', values: "0x20"}
    promql_expr_test:
      - {expr: "failures", eval_time: 1m, exp_samples: []}
      - {expr: "slowness", eval_time: 1m, exp_samples: []}
  - name: two copies, one of them ready
    interval: 5s
    input_series:
      - {series: 'kube_replicaset_status_ready_replicas{namespace="services",replicaset="demo-shop-new"}', values: "1x20"}
      - {series: 'kube_replicaset_status_ready_replicas{namespace="services",replicaset="demo-shop-old"}', values: "0x20"}
      - {series: 'kube_pod_container_status_restarts_total{namespace="services",pod="demo-shop-new-abcde"}', values: "1x20"}
      - {series: 'kube_pod_container_status_restarts_total{namespace="services",pod="demo-shop-old-abcde"}', values: "9x20"}
    promql_expr_test:
      - {expr: "running", eval_time: 1m, exp_samples: [{labels: running, value: 1}]}
  - name: it comes back each time, and dies again
    interval: 5s
    input_series:
      - {series: 'kube_replicaset_status_ready_replicas{namespace="services",replicaset="demo-shop-new"}', values: "1x20"}
      - {series: 'kube_pod_container_status_restarts_total{namespace="services",pod="demo-shop-new-abcde"}', values: "2x20"}
    promql_expr_test:
      - {expr: "running", eval_time: 1m, exp_samples: [{labels: running, value: 0}]}
  - name: the cluster has no room for it, so no program ever started
    interval: 5s
    input_series:
      - {series: 'kube_replicaset_status_ready_replicas{namespace="services",replicaset="demo-shop-new"}', values: "0x20"}
    promql_expr_test:
      - {expr: "running", eval_time: 1m, exp_samples: [{labels: running, value: 0}]}
  - name: one page fails for the few who open it, among many good answers
    interval: 5s
    input_series:
      - {series: 'http_requests_total{service="demo-shop",rollouts_pod_template_hash="new",path="/",status="200"}', values: "0+17x30"}
      - {series: 'http_requests_total{service="demo-shop",rollouts_pod_template_hash="new",path="/pay",status="500"}', values: "0+0.8x30"}
    promql_expr_test:
      - {expr: "page", eval_time: 2m, exp_samples: [{labels: page, value: 1}]}
  - name: one failure on a page is chance
    interval: 5s
    input_series:
      - {series: 'http_requests_total{service="demo-shop",rollouts_pod_template_hash="new",path="/",status="200"}', values: "0+17x30"}
      - {series: 'http_requests_total{service="demo-shop",rollouts_pod_template_hash="new",path="/pay",status="500"}', values: "0x15 1x15"}
    promql_expr_test:
      - {expr: "page", eval_time: 95s, exp_samples: [{labels: page, value: 0}]}
  - name: no page was asked for
    interval: 5s
    promql_expr_test:
      - {expr: "page", eval_time: 1m, exp_samples: []}
      - {expr: "answering", eval_time: 1m, exp_samples: [{labels: answering, value: 1}]}
  - name: it was asked for a minute, and finished nothing
    interval: 5s
    input_series:
      - {series: 'kube_job_owner{namespace="services",job_name="x.traffic.1",owner_name="demo-shop-new-2",pod="a"}', values: "1x20"}
      - {series: 'kube_job_status_succeeded{namespace="services",job_name="x.traffic.1",pod="a"}', values: "1x20"}
    promql_expr_test:
      - {expr: "answering", eval_time: 1m, exp_samples: [{labels: answering, value: 0}]}
  - name: it answered at first, and then stopped
    interval: 5s
    input_series:
      - {series: 'http_requests_total{service="demo-shop",rollouts_pod_template_hash="new",status="200"}', values: "0+6x10 60x30"}
      - {series: 'kube_job_owner{namespace="services",job_name="x.traffic.1",owner_name="demo-shop-new-2",pod="a"}', values: "1x40"}
      - {series: 'kube_job_status_succeeded{namespace="services",job_name="x.traffic.1",pod="a"}', values: "1x40"}
    promql_expr_test:
      - {expr: "answering", eval_time: 1m, exp_samples: [{labels: answering, value: 1}]}
      - {expr: "answering", eval_time: 2m, exp_samples: [{labels: answering, value: 0}]}
  - name: the requests of the checks have not been sent yet, or were another version's
    interval: 5s
    input_series:
      - {series: 'kube_job_owner{namespace="services",job_name="x.traffic.1",owner_name="demo-shop-new-2",pod="a"}', values: "1x20"}
      - {series: 'kube_job_status_succeeded{namespace="services",job_name="x.traffic.1",pod="a"}', values: "0x20"}
      - {series: 'kube_job_owner{namespace="services",job_name="y.traffic.1",owner_name="demo-shop-old-1",pod="a"}', values: "1x20"}
      - {series: 'kube_job_status_succeeded{namespace="services",job_name="y.traffic.1",pod="a"}', values: "1x20"}
    promql_expr_test:
      - {expr: "answering", eval_time: 1m, exp_samples: [{labels: answering, value: 1}]}
`

func TestQueries(t *testing.T) {
	all := render(t)
	var rules []any
	for name, template := range map[string]string{"failures": "demo-shop", "slowness": "demo-shop", "running": "demo-shop-running", "page": "demo-shop", "answering": "demo-shop-running"} {
		rules = append(rules, manifest{"record": name, "expr": strings.ReplaceAll(query(t, all, template, name), "{{args.hash}}", "new")})
	}
	promtool(t, manifest{"groups": []any{manifest{"name": "checks", "rules": rules}}}, queryTests)
}

// promtool runs Prometheus' own tests on rules.
func promtool(t *testing.T, rules any, tests string) {
	t.Helper()
	if err := exec.Command("docker", "version", "--format", "{{.Server.Version}}").Run(); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("Docker is not running")
		}
		t.Skip("needs Docker, which is not running")
	}
	text, err := yaml.Marshal(rules)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	// The image runs as another user, who must be able to read the files.
	for name, text := range map[string]string{"rules.yaml": string(text), "tests.yaml": tests} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("docker", "run", "--rm", "-v", dir+":/rules:ro", "--entrypoint", "/bin/promtool",
		prometheusImage, "test", "rules", "/rules/tests.yaml").CombinedOutput()
	if err != nil {
		t.Errorf("%v: %s", err, out)
	}
}
