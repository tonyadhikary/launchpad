// Package platform installs everything that runs inside the cluster.
package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tonyadhikary/launchpad/internal/cluster"
	"github.com/tonyadhikary/launchpad/internal/run"
)

const (
	servicesNamespace = "services"
	packageSecret     = "ghcr"
)

// Platform works on the launchpad cluster. Owner is a GitHub user name.
type Platform struct {
	Run   run.Runner
	Owner string
}

type object map[string]any

func (p Platform) kubectl(ctx context.Context, stdin string, args ...string) (string, error) {
	return p.Run.Run(ctx, run.Cmd{
		Name:  "kubectl",
		Args:  append([]string{"--context", cluster.Context}, args...),
		Stdin: stdin,
	})
}

func (p Platform) HasPackageToken(ctx context.Context) (bool, error) {
	out, err := p.kubectl(ctx, "", "get", "secret", packageSecret, "-n", servicesNamespace, "--ignore-not-found", "-o", "name")
	if err != nil {
		return false, fmt.Errorf("looking for the package token: %w", err)
	}
	return strings.TrimSpace(out) != "", nil
}

// StorePackageToken saves the token where services use it to download images.
func (p Platform) StorePackageToken(ctx context.Context, login, token string) error {
	auth, err := json.Marshal(object{"auths": object{"ghcr.io": object{"username": login, "password": token}}})
	if err != nil {
		return err
	}
	list, err := json.Marshal(object{
		"apiVersion": "v1",
		"kind":       "List",
		"items": []object{
			{"apiVersion": "v1", "kind": "Namespace", "metadata": object{"name": servicesNamespace}},
			{
				"apiVersion": "v1",
				"kind":       "Secret",
				"type":       "kubernetes.io/dockerconfigjson",
				"metadata":   object{"name": packageSecret, "namespace": servicesNamespace},
				"stringData": object{".dockerconfigjson": string(auth)},
			},
		},
	})
	if err != nil {
		return err
	}
	// Server-side apply keeps kubectl from copying the token into an annotation.
	if _, err := p.kubectl(ctx, string(list), "apply", "--server-side", "-f", "-"); err != nil {
		return fmt.Errorf("storing the package token: %w", err)
	}
	return nil
}
