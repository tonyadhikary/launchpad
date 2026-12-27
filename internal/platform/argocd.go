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

const argoNamespace = "argocd"

//go:embed manifests/argocd-values.yaml
var argoValues string

// helmChart is a program that Launchpad installs with Helm.
type helmChart struct {
	title, release, chart, version, namespace string
	values                                    *string
}

var argoCD = helmChart{
	title:     "Argo CD",
	release:   "argocd",
	chart:     "argo-cd",
	version:   "10.20.14",
	namespace: argoNamespace,
	values:    &argoValues,
}

func (p Platform) helm(ctx context.Context, namespace, stdin string, timeout time.Duration, args ...string) (string, error) {
	return p.Run.Run(ctx, run.Cmd{
		Name:    "helm",
		Args:    append(args, "--namespace", namespace, "--kube-context", cluster.Context),
		Stdin:   stdin,
		Timeout: timeout,
	})
}

// InstallArgoCD installs or updates Argo CD, which installs everything else.
func (p Platform) InstallArgoCD(ctx context.Context) error { return p.install(ctx, argoCD) }

func (p Platform) install(ctx context.Context, c helmChart) error {
	interrupted, err := p.interrupted(ctx, c)
	if err != nil {
		return err
	}
	if interrupted {
		// Helm refuses to touch a release that was interrupted. Removing it is
		// safe: both charts leave what they manage in the cluster.
		if _, err := p.helm(ctx, c.namespace, "", 6*time.Minute, "uninstall", c.release, "--wait"); err != nil {
			return fmt.Errorf("removing an interrupted %s install: %w", c.title, err)
		}
	}
	// Our own limit is longer than Helm's, so that Helm gets to explain a failure.
	_, err = p.helm(ctx, c.namespace, *c.values, 11*time.Minute,
		"upgrade", "--install", c.release, c.chart,
		"--repo", "https://argoproj.github.io/argo-helm",
		"--version", c.version,
		"--create-namespace", "--values", "-",
		"--wait", "--timeout", "10m")
	if err != nil {
		return fmt.Errorf("installing %s: %w", c.title, err)
	}
	return nil
}

func (p Platform) interrupted(ctx context.Context, c helmChart) (bool, error) {
	out, err := p.helm(ctx, c.namespace, "", 0, "status", c.release, "-o", "json")
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			return false, nil
		}
		return false, fmt.Errorf("checking %s: %w", c.title, err)
	}
	var release struct {
		Info struct {
			Status string `json:"status"`
		} `json:"info"`
	}
	if out != "" {
		if err := json.Unmarshal([]byte(out), &release); err != nil {
			return false, fmt.Errorf("checking %s: %w", c.title, err)
		}
	}
	status := release.Info.Status
	return strings.HasPrefix(status, "pending-") || status == "uninstalling", nil
}
