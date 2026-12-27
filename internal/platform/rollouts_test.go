package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"text/template"

	"github.com/Masterminds/sprig/v3"
	"sigs.k8s.io/yaml"
)

func TestInstallRollouts(t *testing.T) {
	f := inCluster(map[string]string{"helm status": `{"info":{"status":"pending-install"}}`})
	if err := (Platform{Run: f}).InstallRollouts(context.Background()); err != nil {
		t.Fatal(err)
	}
	removed, _ := find(f, "helm uninstall argo-rollouts")
	i, c := find(f, "helm upgrade --install argo-rollouts argo-rollouts")
	if removed < 0 || i < removed {
		t.Fatalf("uninstall was call %d, install was call %d", removed, i)
	}
	for _, want := range []string{"--version 2.44.2", "--kube-context k3d-launchpad", "--namespace argo-rollouts", "--wait", "--values -"} {
		if !strings.Contains(line(c), want) {
			t.Errorf("install lacks %q", want)
		}
	}
	if !strings.Contains(c.Stdin, "ReleaseUndone") {
		t.Error("the settings were not passed")
	}
}

type measured struct{ name, phase, value string }

// checked is an analysis run as Argo Rollouts hands it to the message.
func checked(phase, step, message string, results ...measured) string {
	var all []string
	for _, r := range results {
		all = append(all, fmt.Sprintf(`{"name":%q,"phase":%q,"measurements":[{"phase":"Error"},{"phase":%q,"value":%q}]}`, r.name, r.phase, r.phase, r.value))
	}
	labels := `{}`
	if step != "" {
		labels = `{"step-index":"` + step + `"}`
	}
	return fmt.Sprintf(`{"metadata":{"labels":%s},"status":{"phase":%q,"message":%q,"metricResults":[%s]}}`, labels, phase, message, strings.Join(all, ","))
}

func TestMessage(t *testing.T) {
	var values struct {
		Notifications struct {
			Notifiers, Templates, Triggers map[string]string
		}
	}
	if err := yaml.Unmarshal([]byte(rolloutsValues), &values); err != nil {
		t.Fatal(err)
	}
	var message struct {
		Webhook struct {
			Alertmanager struct{ Method, Path, Body string }
		}
	}
	if err := yaml.Unmarshal([]byte(values.Notifications.Templates["template.undone"]), &message); err != nil {
		t.Fatal(err)
	}
	body := template.Must(template.New("").Funcs(sprig.TxtFuncMap()).Parse(message.Webhook.Alertmanager.Body))

	old := checked("Successful", "", "Run Terminated", measured{"old-version", "Successful", `"a1b2c3d4e5f6"`}, measured{"traffic", "Failed", ""})
	const first = "demo-shop: release e4f5a6b was undone. a1b2c3d keeps running.\n"
	for _, tc := range []struct{ name, runs, want string }{
		{"failures", "[" + checked("Failed", "1", "", measured{"slowness", "Successful", "[0.2]"}, measured{"failures", "Failed", "[0.4081632653061224]"}) + "," + old + "]",
			first + "41% of requests failed while it had 10% of the traffic. The limit is 5%."},
		{"slowness", "[" + old + "," + checked("Failed", "3", "", measured{"slowness", "Failed", "[0.812]"}, measured{"failures", "Successful", "[0]"}) + "]",
			first + "More than 5% of requests took longer than 0.5 seconds while it had 50% of the traffic."},
		{"one page", "[" + checked("Failed", "3", "", measured{"page", "Failed", "[1]"}, measured{"failures", "Successful", "[0.04]"}, measured{"slowness", "Successful", "[0]"}) + "," + old + "]",
			first + "100% of the requests to one page failed while it had 50% of the traffic. The limit is 5%."},
		{"every page", "[" + checked("Failed", "1", "", measured{"failures", "Failed", "[0.4]"}, measured{"page", "Failed", "[0.6]"}) + "," + old + "]",
			first + "40% of requests failed while it had 10% of the traffic. The limit is 5%."},
		{"hangs", "[" + checked("Failed", "", "", measured{"old-version", "Successful", `"a1b2c3d4e5f6"`}, measured{"answering", "Failed", "[0]"}) + "]",
			first + "It reported no finished request for a minute."},
		{"only settings", "[" + checked("Failed", "", "", measured{"old-version", "Successful", `"e4f5a6b7c8d9"`}, measured{"running", "Failed", "[0]"}) + "]",
			"demo-shop: the new settings were undone. e4f5a6b keeps running with the old ones.\nIt did not start, or it stopped. launchpad status demo-shop says more."},
		{"running", "[" + checked("Failed", "", "", measured{"old-version", "Successful", `"a1b2c3d4e5f6"`}, measured{"running", "Failed", "[0]"}) + "]",
			first + "It did not start, or it stopped. launchpad status demo-shop says more."},
		{"the old version is unknown", "[" + checked("Failed", "", "", measured{"running", "Failed", "[0]"}) + "]",
			"demo-shop: release e4f5a6b was undone.\nIt did not start, or it stopped. launchpad status demo-shop says more."},
		{"a check that cannot run", "[" + checked("Error", "", `metrics[2] is "invalid"`) + "]",
			"demo-shop: release e4f5a6b was undone.\nIts checks could not run: metrics[2] is \"invalid\""},
		{"no checks", "null", "demo-shop: release e4f5a6b was undone.\nstopped by hand"},
	} {
		var data map[string]any
		if err := json.Unmarshal([]byte(`{"analysisRuns":`+tc.runs+`,"rollout":{
			"metadata":{"name":"demo-shop","annotations":{"launchpad-max-failures":"0.05","launchpad-max-seconds":"0.5"}},
			"spec":{"template":{"spec":{"containers":[{"image":"ghcr.io/someone/demo-shop:e4f5a6b7c8d9"}]}}},
			"status":{"currentPodHash":"abc12","message":"stopped by hand"}}}`), &data); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := body.Execute(&out, data); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		var alerts []struct{ Labels, Annotations map[string]string }
		if err := json.Unmarshal(out.Bytes(), &alerts); err != nil {
			t.Fatalf("%s: %v in %s", tc.name, err, out.String())
		}
		a := alerts[0]
		if a.Annotations["summary"] != tc.want {
			t.Errorf("%s:\n%s\nwant\n%s", tc.name, a.Annotations["summary"], tc.want)
		}
		if a.Labels["alertname"] != "ReleaseUndone" || a.Labels["service"] != "demo-shop" || a.Labels["release"] != "abc12" {
			t.Errorf("%s: labels %v", tc.name, a.Labels)
		}
	}

	n := values.Notifications
	if !strings.Contains(n.Notifiers["service.webhook.alertmanager"], "http://monitoring-kube-prometheus-alertmanager.monitoring:9093/api/v2/alerts") {
		t.Errorf("sends to %v", n.Notifiers)
	}
	if on := n.Triggers["trigger.on-undone"]; !strings.Contains(on, "rollout.status.abort == true") || !strings.Contains(on, "oncePer: rollout.status.abortedAt") ||
		// Otherwise the next release is blamed for the last one.
		!strings.Contains(on, "int(rollout.status.observedGeneration) == int(rollout.metadata.generation)") {
		t.Errorf("sends when %v", n.Triggers)
	}
}

func TestPromote(t *testing.T) {
	f := inCluster(nil)
	if err := (Platform{Run: f}).Promote(context.Background(), "shop", "abc12"); err != nil {
		t.Fatal(err)
	}
	note, _ := find(f, "annotate replicaset shop-abc12 -n services launchpad-returned-to=true")
	skip, c := find(f, "patch rollout shop -n services --subresource=status")
	if note < 0 || skip < note || !strings.Contains(line(c), `{"status":{"promoteFull":true}}`) {
		t.Errorf("note was call %d, promotion was call %d: %s", note, skip, line(c))
	}
	f = inCluster(map[string]string{"annotate replicaset": "error: connection refused"})
	if err := (Platform{Run: f}).Promote(context.Background(), "shop", "abc12"); err == nil {
		t.Error("expected an error")
	}
	if i, _ := find(f, "patch rollout"); i >= 0 {
		t.Error("skipped the checks without a note, so the version would look untested later")
	}
}
