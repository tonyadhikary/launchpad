package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"sigs.k8s.io/yaml"

	"github.com/tonyadhikary/launchpad/internal/cluster"
	"github.com/tonyadhikary/launchpad/internal/github"
	"github.com/tonyadhikary/launchpad/internal/platform"
)

const valuesFile = "deploy/values.yaml"

// ErrDeclined means that the person answered no.
var ErrDeclined = errors.New("nothing was changed")

type waits struct{ build, noBuild, live time.Duration }

// These are variables so that tests do not have to wait.
var (
	every  = 5 * time.Second
	limits = waits{build: 15 * time.Minute, noBuild: 2 * time.Minute, live: 5 * time.Minute}
)

// Manager carries out the commands for services. GitHub holds the only record
// of what should run, so nothing is remembered between commands.
type Manager struct {
	GitHub   github.Client
	Platform platform.Platform
	Release  string // the tag of the shared workflow that new services use

	CheckToken func(ctx context.Context) error // the token that downloads images
	Get        func(ctx context.Context, name string) (version string, err error)
	Confirm    func(question string) bool
	Say        func(string)
}

func Address(name string) string {
	return fmt.Sprintf("http://%s.localhost:%d", name, cluster.WebPort)
}

// Get asks a service for its version. It connects to this computer directly,
// because Windows may not resolve .localhost outside a browser. The version is
// "" when the first page does not mention one.
func Get(ctx context.Context, name string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/", cluster.WebPort), nil)
	if err != nil {
		return "", err
	}
	req.Host = name + ".localhost"
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("it answers with status %d", resp.StatusCode)
	}
	var page struct{ Version string }
	_ = json.NewDecoder(resp.Body).Decode(&page)
	return page.Version, nil
}

func entryPath(name string) string { return "services/" + name + ".yaml" }

func entry(owner, name string) string {
	return fmt.Sprintf("name: %s\nrepo: https://github.com/%s/%s.git\n", name, owner, name)
}

// registered finds the entry of a service. It fails when the entry belongs to
// another repository.
func (m Manager) registered(ctx context.Context, name string) (github.File, bool, error) {
	file, err := m.GitHub.ReadFile(ctx, github.StateRepo, entryPath(name))
	if errors.Is(err, github.ErrNotFound) {
		return file, false, nil
	}
	if err != nil {
		return file, false, err
	}
	var have, want struct{ Name, Repo string }
	_ = yaml.Unmarshal([]byte(entry(m.GitHub.Owner, name)), &want)
	if err := yaml.Unmarshal([]byte(file.Text), &have); err != nil {
		return file, false, fmt.Errorf("reading %s in %s: %w", entryPath(name), github.StateRepo, err)
	}
	if have != want {
		return file, false, refuse("%s in %s names the repository %s, not %s", entryPath(name), github.StateRepo, have.Repo, want.Repo)
	}
	return file, true, nil
}

// refusal is a reason that trying again does not change.
type refusal struct{ error }

func (r refusal) Unwrap() error { return r.error }

func refuse(format string, args ...any) error { return refusal{fmt.Errorf(format, args...)} }

// step names what was being done when something fails, and what to do next.
func step(doing, again string, err error) error {
	if errors.As(err, new(refusal)) || err == nil {
		return err
	}
	return fmt.Errorf("%s failed: %w\n\nNothing needs cleaning up. Run %s again to continue", doing, err, again)
}
