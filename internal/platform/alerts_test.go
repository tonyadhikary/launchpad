package platform

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

func TestAlertSettings(t *testing.T) {
	const webhook = "https://discord.com/api/webhooks/1/secret"
	for _, address := range []string{webhook, ""} {
		f := inCluster(nil)
		if err := (Platform{Run: f}).StoreAlertSettings(context.Background(), address); err != nil {
			t.Fatal(err)
		}
		_, c := find(f, "apply")
		if strings.Contains(line(c), "secret") {
			t.Error("the webhook is in the arguments")
		}
		var list struct {
			Items []struct {
				Metadata   struct{ Name, Namespace string }
				StringData map[string]string
			}
		}
		if err := json.Unmarshal([]byte(c.Stdin), &list); err != nil {
			t.Fatal(err)
		}
		s := list.Items[1]
		if s.Metadata.Name != "alertmanager-launchpad" || s.Metadata.Namespace != "monitoring" {
			t.Errorf("secret %+v", s.Metadata)
		}
		var config struct {
			Route struct {
				Receiver string
				GroupBy  []string `json:"group_by"`
				Repeat   string   `json:"repeat_interval"`
			}
			Receivers []struct {
				Name    string
				Discord []struct {
					URL string `json:"webhook_url"`
				} `json:"discord_configs"`
			}
		}
		if err := yaml.Unmarshal([]byte(s.StringData["alertmanager.yaml"]), &config); err != nil {
			t.Fatal(err)
		}
		if len(config.Receivers) != 1 || config.Receivers[0].Name != config.Route.Receiver || config.Route.GroupBy[0] != "service" || config.Route.Repeat != "4h" {
			t.Errorf("settings: route %+v", config.Route)
		}
		d := config.Receivers[0].Discord
		if address == "" && len(d) != 0 || address != "" && (len(d) != 1 || d[0].URL != address) {
			t.Errorf("Discord entries: %d", len(d))
		}
	}
}

func TestHasAlertSettings(t *testing.T) {
	for out, want := range map[string]bool{"secret/alertmanager-launchpad\n": true, "": false} {
		f := inCluster(map[string]string{"get secret alertmanager-launchpad -n monitoring": out})
		if got, err := (Platform{Run: f}).HasAlertSettings(context.Background()); err != nil || got != want {
			t.Errorf("%q: %v, %v", out, got, err)
		}
	}
}

func TestRetryIfFailed(t *testing.T) {
	for phase, want := range map[string]bool{"Failed": true, "Error": true, "Running": false, "Succeeded": false, "": false} {
		f := inCluster(map[string]string{"get application shop": `{"status":{"operationState":{"phase":"` + phase + `"}}}`})
		if err := (Platform{Run: f}).RetryIfFailed(context.Background(), "shop"); err != nil {
			t.Fatal(err)
		}
		if i, _ := find(f, `patch application shop -n argocd --type merge -p {"operation":{"sync":{}}}`); (i >= 0) != want {
			t.Errorf("%q: tried again: %v", phase, i >= 0)
		}
	}
}

func TestInstallMonitoringLooksAgain(t *testing.T) {
	quick(t)
	f := inCluster(map[string]string{"get application": healthyApp})
	if err := (Platform{Run: f}).InstallMonitoring(context.Background()); err != nil {
		t.Fatal(err)
	}
	applied, _ := find(f, "patch application")
	refreshed, _ := find(f, "annotate application monitoring -n argocd argocd.argoproj.io/refresh=normal --overwrite")
	if applied >= 0 || refreshed < 0 {
		t.Errorf("patched at %d, refreshed at %d", applied, refreshed)
	}
}
