package platform

import (
	"context"
	"encoding/json"
	"fmt"
)

const alertSecret = "alertmanager-launchpad" // also named in manifests/monitoring.yaml

// StoredWebhook returns the Discord webhook from the alert settings, which is
// "" when the owner chose to go without. Settings that cannot be read count as
// not stored. Errors never contain what was read.
func (p Platform) StoredWebhook(ctx context.Context) (address string, stored bool, err error) {
	out, err := p.kubectl(ctx, "", "get", "secret", alertSecret, "-n", monitoringNamespace, "--ignore-not-found", "-o", "json")
	if err != nil {
		return "", false, fmt.Errorf("looking for the alert settings: %w", err)
	}
	var secret struct{ Data map[string][]byte }
	var settings struct {
		Receivers []struct {
			Discord []struct {
				URL string `json:"webhook_url"`
			} `json:"discord_configs"`
		}
	}
	if json.Unmarshal([]byte(out), &secret) != nil || json.Unmarshal(secret.Data["alertmanager.yaml"], &settings) != nil {
		return "", false, nil
	}
	for _, r := range settings.Receivers {
		for _, d := range r.Discord {
			return d.URL, true, nil
		}
	}
	return "", true, nil
}

// StoreAlertSettings writes the whole Alertmanager configuration. It is a
// Secret because the webhook's address is one. An empty webhook means that
// alerts show up in Prometheus only.
func (p Platform) StoreAlertSettings(ctx context.Context, webhook string) error {
	route := object{
		"receiver":        "nobody",
		"group_by":        []string{"service"},
		"group_wait":      "10s",
		"group_interval":  "1m",
		"repeat_interval": "4h",
	}
	receivers := []object{{"name": "nobody"}}
	if webhook != "" {
		route["receiver"] = "discord"
		// An undone release is news, not a state that ends.
		route["routes"] = []object{{
			"receiver":   "discord-releases",
			"matchers":   []string{`alertname="ReleaseUndone"`},
			"group_by":   []string{"service", "release"},
			"group_wait": "0s",
		}}
		receivers = []object{
			{"name": "discord", "discord_configs": []object{{
				"webhook_url":   webhook,
				"send_resolved": true,
				"title":         `{{ .CommonLabels.service }}: {{ if eq .Status "firing" }}problem{{ else }}solved{{ end }}`,
				"message":       `{{ range .Alerts }}{{ if eq .Status "resolved" }}No longer true: {{ end }}{{ .Annotations.summary }}{{ "\n" }}{{ end }}`,
			}}},
			{"name": "discord-releases", "discord_configs": []object{{
				"webhook_url":   webhook,
				"send_resolved": false,
				"title":         "Release undone",
				"message":       "{{ .CommonAnnotations.summary }}",
			}}},
		}
	}
	// JSON is also valid YAML.
	settings, err := json.Marshal(object{"route": route, "receivers": receivers})
	if err != nil {
		return err
	}
	if err := p.apply(ctx, namespace(monitoringNamespace), object{
		"apiVersion": "v1",
		"kind":       "Secret",
		"metadata":   object{"name": alertSecret, "namespace": monitoringNamespace},
		"stringData": object{"alertmanager.yaml": string(settings)},
	}); err != nil {
		return fmt.Errorf("saving the alert settings: %w", err)
	}
	return nil
}
