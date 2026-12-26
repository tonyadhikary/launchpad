package platform

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/tonyadhikary/launchpad/internal/cluster"
	"github.com/tonyadhikary/launchpad/internal/run"
)

const (
	argoNamespace    = "argocd"
	argoChartVersion = "10.20.14"
)

//go:embed manifests/argocd-values.yaml
var argoValues string

// pollEvery is a variable so that tests do not have to wait.
var pollEvery = 3 * time.Second

func (p Platform) helm(ctx context.Context, stdin string, timeout time.Duration, args ...string) (string, error) {
	return p.Run.Run(ctx, run.Cmd{
		Name:    "helm",
		Args:    append(args, "--namespace", argoNamespace, "--kube-context", cluster.Context),
		Stdin:   stdin,
		Timeout: timeout,
	})
}

// InstallArgoCD installs or updates Argo CD, which installs everything else.
func (p Platform) InstallArgoCD(ctx context.Context) error {
	interrupted, err := p.argoInterrupted(ctx)
	if err != nil {
		return err
	}
	if interrupted {
		// Helm refuses to touch a release that was interrupted. Removing it is
		// safe: the chart leaves the list of applications in the cluster.
		if _, err := p.helm(ctx, "", 6*time.Minute, "uninstall", "argocd", "--wait"); err != nil {
			return fmt.Errorf("removing an interrupted Argo CD install: %w", err)
		}
	}
	// Our own limit is longer than Helm's, so that Helm gets to explain a failure.
	_, err = p.helm(ctx, argoValues, 11*time.Minute,
		"upgrade", "--install", "argocd", "argo-cd",
		"--repo", "https://argoproj.github.io/argo-helm",
		"--version", argoChartVersion,
		"--create-namespace", "--values", "-",
		"--wait", "--timeout", "10m")
	if err != nil {
		return fmt.Errorf("installing Argo CD: %w", err)
	}
	return nil
}

func (p Platform) argoInterrupted(ctx context.Context) (bool, error) {
	out, err := p.helm(ctx, "", 0, "status", "argocd", "-o", "json")
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			return false, nil
		}
		return false, fmt.Errorf("checking Argo CD: %w", err)
	}
	var release struct {
		Info struct {
			Status string `json:"status"`
		} `json:"info"`
	}
	if out != "" {
		if err := json.Unmarshal([]byte(out), &release); err != nil {
			return false, fmt.Errorf("checking Argo CD: %w", err)
		}
	}
	status := release.Info.Status
	return strings.HasPrefix(status, "pending-") || status == "uninstalling", nil
}

// WaitForApp waits until Argo CD reports the application as synced and healthy.
func (p Platform) WaitForApp(ctx context.Context, name string, timeout time.Duration) error {
	limited, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	last := "no answer yet"
	for {
		ready, detail := p.appStatus(limited, name)
		if ready {
			return nil
		}
		// An answer cut short by the limit says nothing about the application.
		if limited.Err() == nil {
			last = detail
		}
		select {
		case <-limited.Done():
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("%s was not ready after %s: %s", name, timeout, last)
		case <-time.After(pollEvery):
		}
	}
}

func (p Platform) appStatus(ctx context.Context, name string) (ready bool, detail string) {
	out, err := p.kubectl(ctx, "", "get", "application", name, "-n", argoNamespace, "-o", "json")
	if err != nil {
		return false, err.Error()
	}
	var app struct {
		Status struct {
			Sync   struct{ Status string }
			Health struct{ Status, Message string }
			// The result of the last attempt to change the cluster.
			OperationState struct{ Phase, Message string }
			Conditions     []struct{ Message string }
		}
	}
	if err := json.Unmarshal([]byte(out), &app); err != nil {
		return false, errors.Join(errors.New("unreadable status"), err).Error()
	}
	s := app.Status
	if s.Sync.Status == "Synced" && s.Health.Status == "Healthy" {
		return true, ""
	}
	parts := []string{fmt.Sprintf("sync %s, health %s", orUnknown(s.Sync.Status), orUnknown(s.Health.Status))}
	if s.Health.Message != "" {
		parts = append(parts, s.Health.Message)
	}
	if s.OperationState.Phase != "Succeeded" && s.OperationState.Message != "" {
		parts = append(parts, s.OperationState.Message)
	}
	for _, c := range s.Conditions {
		parts = append(parts, c.Message)
	}
	return false, strings.Join(parts, ". ")
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}
