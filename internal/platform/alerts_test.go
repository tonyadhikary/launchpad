package platform

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

const webhook = "https://discord.com/api/webhooks/1/secret"

type alertConfig struct {
	Route struct {
		Receiver string
		GroupBy  []string `json:"group_by"`
		Repeat   string   `json:"repeat_interval"`
		Routes   []struct {
			Matchers []string
			Receiver string
			GroupBy  []string `json:"group_by"`
			Wait     string   `json:"group_wait"`
		}
	}
	Receivers []struct {
		Name    string
		Discord []struct {
			URL      string `json:"webhook_url"`
			Resolved *bool  `json:"send_resolved"`
		} `json:"discord_configs"`
	}
}

// storeAlerts returns the Secret's text as the cluster would keep it.
func storeAlerts(t *testing.T, address string) string {
	t.Helper()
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
	return s.StringData["alertmanager.yaml"]
}

func TestAlertSettings(t *testing.T) {
	for _, address := range []string{webhook, ""} {
		var config alertConfig
		if err := yaml.Unmarshal([]byte(storeAlerts(t, address)), &config); err != nil {
			t.Fatal(err)
		}
		if config.Receivers[0].Name != config.Route.Receiver || config.Route.GroupBy[0] != "service" || config.Route.Repeat != "4h" {
			t.Errorf("settings: route %+v", config.Route)
		}
		if address == "" {
			if len(config.Receivers) != 1 || len(config.Receivers[0].Discord) != 0 || len(config.Route.Routes) != 0 {
				t.Errorf("sends without an address: %+v", config)
			}
			continue
		}
		// An undone release is news, not a state: sent at once, and never "solved".
		undone := config.Route.Routes[0]
		if undone.Matchers[0] != `alertname="ReleaseUndone"` || undone.Wait != "0s" || !slices.Equal(undone.GroupBy, []string{"service", "release"}) {
			t.Errorf("undone releases: %+v", undone)
		}
		for i, resolved := range []bool{true, false} {
			d := config.Receivers[i].Discord
			if len(d) != 1 || d[0].URL != address || d[0].Resolved == nil || *d[0].Resolved != resolved {
				t.Errorf("Discord %d is wrong", i)
			}
		}
		if config.Receivers[1].Name != undone.Receiver {
			t.Error("undone releases go nowhere")
		}
	}
}

func inSecret(text string) string {
	return `{"data":{"alertmanager.yaml":"` + base64.StdEncoding.EncodeToString([]byte(text)) + `"}}`
}

func TestStoredWebhook(t *testing.T) {
	// As written by Launchpad 0.2.0.
	old := `{"receivers":[{"name":"discord","discord_configs":[{"webhook_url":"` + webhook + `"}]}],"route":{"receiver":"discord"}}`
	for _, tc := range []struct {
		name, out, address string
		stored             bool
	}{
		{"none", "", "", false},
		{"now", inSecret(storeAlerts(t, webhook)), webhook, true},
		{"0.2.0", inSecret(old), webhook, true},
		{"without Discord", inSecret(storeAlerts(t, "")), "", true},
		{"unreadable", inSecret("route: [" + webhook), "", false},
	} {
		f := inCluster(map[string]string{"get secret alertmanager-launchpad -n monitoring": tc.out})
		address, stored, err := (Platform{Run: f}).StoredWebhook(context.Background())
		if err != nil || address != tc.address || stored != tc.stored {
			t.Errorf("%s: stored %v, right address %v, %v", tc.name, stored, address == tc.address, err)
		}
	}
	f := inCluster(map[string]string{"get secret alertmanager-launchpad": "error: connection refused"})
	if _, _, err := (Platform{Run: f}).StoredWebhook(context.Background()); err == nil {
		t.Error("expected an error")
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
