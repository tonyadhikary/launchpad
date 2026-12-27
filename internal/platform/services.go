package platform

import (
	"context"
	_ "embed"
	"fmt"
	"regexp"
	"strings"

	"github.com/tonyadhikary/launchpad/internal/run"
)

//go:embed manifests/services.yaml
var servicesList string

var validOwner = regexp.MustCompile(`^[A-Za-z0-9-]+$`)

// CheckRepositories makes sure that Argo CD, which has no GitHub sign-in, can
// read the chart and the list of services.
func (p Platform) CheckRepositories(ctx context.Context) error {
	for _, name := range []string{"launchpad", "launchpad-state"} {
		repo := p.Owner + "/" + name
		out, err := p.Run.Run(ctx, run.Cmd{Name: "gh", Args: []string{"api", "repos/" + repo, "--jq", ".visibility"}})
		if err != nil {
			return fmt.Errorf("cannot read %s on GitHub. Launchpad needs your own public copy of it, see \"Run it\" in the README (%w)", repo, err)
		}
		if visibility := strings.TrimSpace(out); visibility != "public" {
			return fmt.Errorf("%s is %s on GitHub, but it must be public, see \"Run it\" in the README", repo, visibility)
		}
	}
	return nil
}

// InstallServices tells Argo CD to run every service in the launchpad-state
// repository, and waits until it has read that list.
func (p Platform) InstallServices(ctx context.Context) error {
	if !validOwner.MatchString(p.Owner) {
		return fmt.Errorf("%q is not a GitHub user name", p.Owner)
	}
	manifest := strings.ReplaceAll(servicesList, "OWNER", p.Owner)
	if _, err := p.kubectl(ctx, manifest, "apply", "--server-side", "-f", "-"); err != nil {
		return fmt.Errorf("adding the service list: %w", err)
	}
	_, err := p.kubectl(ctx, "", "wait", "applicationset/services", "-n", argoNamespace,
		"--for=condition=ResourcesUpToDate", "--timeout=90s")
	if err == nil {
		return nil
	}
	reason, detailErr := p.kubectl(ctx, "", "get", "applicationset", "services", "-n", argoNamespace,
		"-o", `jsonpath={.status.conditions[?(@.type=="ErrorOccurred")].message}`)
	if detailErr != nil || strings.TrimSpace(reason) == "" {
		return fmt.Errorf("reading the service list: %w", err)
	}
	return fmt.Errorf("reading the service list from %s/launchpad-state: %s", p.Owner, strings.TrimSpace(reason))
}
