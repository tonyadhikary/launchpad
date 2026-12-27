package platform

import (
	"context"
	_ "embed"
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
