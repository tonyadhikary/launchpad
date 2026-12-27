package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

const alertSecret = "alertmanager-launchpad" // also named in manifests/monitoring.yaml

func (p Platform) HasAlertSettings(ctx context.Context) (bool, error) {
	out, err := p.kubectl(ctx, "", "get", "secret", alertSecret, "-n", monitoringNamespace, "--ignore-not-found", "-o", "name")
	if err != nil {
		return false, fmt.Errorf("looking for the alert settings: %w", err)
	}
	return strings.TrimSpace(out) != "", nil
}

// StoreAlertSettings writes the whole Alertmanager configuration. It is a
// Secret because the webhook's address is one. An empty webhook means that
// alerts show up in Prometheus only.
func (p Platform) StoreAlertSettings(ctx context.Context, webhook string) error {
	receiver := object{"name": "nobody"}
	if webhook != "" {
		receiver = object{"name": "discord", "discord_configs": []object{{
			"webhook_url":   webhook,
			"send_resolved": true,
			"title":         `{{ .CommonLabels.service }}: {{ if eq .Status "firing" }}problem{{ else }}solved{{ end }}`,
			"message":       `{{ range .Alerts }}{{ if eq .Status "resolved" }}No longer true: {{ end }}{{ .Annotations.summary }}{{ "\n" }}{{ end }}`,
		}}}
	}
	// JSON is also valid YAML.
	settings, err := json.Marshal(object{
		"route": object{
			"receiver":        receiver["name"],
			"group_by":        []string{"service"},
			"group_wait":      "10s",
			"group_interval":  "1m",
			"repeat_interval": "4h",
		},
		"receivers": []object{receiver},
	})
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
