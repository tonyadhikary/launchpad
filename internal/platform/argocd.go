package platform

import (
	"context"
	_ "embed"
	"encoding/json"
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
