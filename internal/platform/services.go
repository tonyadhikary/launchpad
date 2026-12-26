package platform

import (
	"context"
	_ "embed"
	"fmt"
	"regexp"
	"strings"
)

//go:embed manifests/services.yaml
var servicesList string

var validOwner = regexp.MustCompile(`^[A-Za-z0-9-]+$`)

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
