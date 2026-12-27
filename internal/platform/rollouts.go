package platform

import (
	"context"
	_ "embed"
	"fmt"
)

//go:embed manifests/rollouts-values.yaml
var rolloutsValues string

var argoRollouts = helmChart{
	title:     "Argo Rollouts",
	release:   "argo-rollouts",
	chart:     "argo-rollouts",
	version:   "2.44.2",
	namespace: "argo-rollouts",
	values:    &rolloutsValues,
}

// InstallRollouts installs or updates Argo Rollouts, which releases new
// versions step by step. It needs monitoring, because it is measured too.
func (p Platform) InstallRollouts(ctx context.Context) error { return p.install(ctx, argoRollouts) }

// ReturnedNote marks a version that got all traffic without checks.
const ReturnedNote = "launchpad-returned-to"

// Promote gives the newest release of a service all traffic without checks, as
// soon as its copies are ready. The note comes first: checks that end early
// would otherwise make the version look untested.
func (p Platform) Promote(ctx context.Context, name, hash string) error {
	if _, err := p.kubectl(ctx, "", "annotate", "replicaset", name+"-"+hash, "-n", "services", ReturnedNote+"=true", "--overwrite"); err != nil {
		return fmt.Errorf("skipping the checks: %w", err)
	}
	if _, err := p.kubectl(ctx, "", "patch", "rollout", name, "-n", "services", "--subresource=status", "--type=merge", "-p", `{"status":{"promoteFull":true}}`); err != nil {
		return fmt.Errorf("skipping the checks: %w", err)
	}
	return nil
}
