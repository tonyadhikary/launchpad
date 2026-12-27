package platform

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	monitoringNamespace = "monitoring"
	grafanaSecret       = "grafana-admin"
)

//go:embed manifests/monitoring.yaml
var monitoringApp string

//go:embed manifests/dashboard.json
var dashboard string

// InstallMonitoring installs Prometheus and Grafana, with a dashboard that
// covers every service.
func (p Platform) InstallMonitoring(ctx context.Context) error {
	if err := p.ensureGrafanaPassword(ctx); err != nil {
		return err
	}
	if err := p.apply(ctx, namespace(monitoringNamespace), object{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata": object{
			"name":      "launchpad-services",
			"namespace": monitoringNamespace,
			"labels":    object{"grafana_dashboard": "1"},
		},
		"data": object{"launchpad-services.json": dashboard},
	}); err != nil {
		return fmt.Errorf("adding the dashboard: %w", err)
	}
	if _, err := p.kubectl(ctx, monitoringApp, "apply", "--server-side", "-f", "-"); err != nil {
		return fmt.Errorf("installing monitoring: %w", err)
	}
	if err := errors.Join(p.RefreshApp(ctx, "monitoring"), p.RetryIfFailed(ctx, "monitoring")); err != nil {
		return fmt.Errorf("installing monitoring: %w", err)
	}
	return p.WaitForApp(ctx, "monitoring", 10*time.Minute)
}

// ensureGrafanaPassword creates the password once. The chart could make one,
// but it would change on every sync.
func (p Platform) ensureGrafanaPassword(ctx context.Context) error {
	out, err := p.kubectl(ctx, "", "get", "secret", grafanaSecret, "-n", monitoringNamespace, "--ignore-not-found", "-o", "name")
	if err != nil {
		return fmt.Errorf("looking for the Grafana password: %w", err)
	}
	if strings.TrimSpace(out) != "" {
		return nil
	}
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return err
	}
	err = p.apply(ctx, namespace(monitoringNamespace), object{
		"apiVersion": "v1",
		"kind":       "Secret",
		"metadata":   object{"name": grafanaSecret, "namespace": monitoringNamespace},
		"stringData": object{"admin-user": "admin", "admin-password": hex.EncodeToString(random)},
	})
	if err != nil {
		return fmt.Errorf("saving the Grafana password: %w", err)
	}
	return nil
}

func namespace(name string) object {
	return object{"apiVersion": "v1", "kind": "Namespace", "metadata": object{"name": name}}
}

// apply sends objects to the cluster. Server-side apply keeps kubectl from
// copying secrets into an annotation.
func (p Platform) apply(ctx context.Context, items ...object) error {
	list, err := json.Marshal(object{"apiVersion": "v1", "kind": "List", "items": items})
	if err != nil {
		return err
	}
	_, err = p.kubectl(ctx, string(list), "apply", "--server-side", "-f", "-")
	return err
}
