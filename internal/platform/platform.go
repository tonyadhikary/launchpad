// Package platform installs everything that runs inside the cluster.
package platform

import (
	"context"
	"encoding/json"
	"errors"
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

// StoredToken returns the token that downloads images, or "" when there is
// none. Its errors do not contain what was read.
func (p Platform) StoredToken(ctx context.Context) (string, error) {
	out, err := p.kubectl(ctx, "", "get", "secret", packageSecret, "-n", servicesNamespace, "--ignore-not-found", "-o", "json")
	if err != nil {
		return "", fmt.Errorf("looking for the GitHub token: %w", err)
	}
	if strings.TrimSpace(out) == "" {
		return "", nil
	}
	var secret struct{ Data map[string][]byte }
	var docker struct {
		Auths map[string]struct{ Password string }
	}
	if json.Unmarshal([]byte(out), &secret) != nil || json.Unmarshal(secret.Data[".dockerconfigjson"], &docker) != nil {
		return "", errors.New("the stored GitHub token cannot be read. Replace it with launchpad up --new-token")
	}
	return docker.Auths["ghcr.io"].Password, nil
}

// StorePackageToken saves the token where services use it to download images.
func (p Platform) StorePackageToken(ctx context.Context, login, token string) error {
	auth, err := json.Marshal(object{"auths": object{"ghcr.io": object{"username": login, "password": token}}})
	if err != nil {
		return err
	}
	err = p.apply(ctx, namespace(servicesNamespace), object{
		"apiVersion": "v1",
		"kind":       "Secret",
		"type":       "kubernetes.io/dockerconfigjson",
		"metadata":   object{"name": packageSecret, "namespace": servicesNamespace},
		"stringData": object{".dockerconfigjson": string(auth)},
	})
	if err != nil {
		return fmt.Errorf("storing the package token: %w", err)
	}
	return nil
}
