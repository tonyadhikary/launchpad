package platform

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/tonyadhikary/launchpad/internal/github"
	"github.com/tonyadhikary/launchpad/internal/run"
)

//go:embed manifests/services.yaml
var servicesList string

var validOwner = regexp.MustCompile(`^[A-Za-z0-9-]+$`)

var chartTag = regexp.MustCompile(`targetRevision: (v[0-9.]+)`)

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
	// GitHub's website updates a fork without its tags.
	tag := chartTag.FindStringSubmatch(servicesList)[1]
	repo := p.Owner + "/launchpad"
	if _, err := p.Run.Run(ctx, run.Cmd{Name: "gh", Args: []string{"api", "repos/" + repo + "/git/ref/tags/" + tag}}); err != nil {
		return fmt.Errorf("cannot find the tag %s in %s. If your fork lacks it, run this in your copy of launchpad:\n"+
			"git fetch https://github.com/tonyadhikary/launchpad.git tag %s\ngit push origin %s\n(%w)", tag, repo, tag, tag, err)
	}
	return nil
}

// InstallServices tells Argo CD to run every service in the launchpad-state
// repository, and waits until it knows each of them.
func (p Platform) InstallServices(ctx context.Context) error {
	if !validOwner.MatchString(p.Owner) {
		return fmt.Errorf("%q is not a GitHub user name", p.Owner)
	}
	manifest := strings.ReplaceAll(servicesList, "OWNER", p.Owner)
	if _, err := p.kubectl(ctx, manifest, "apply", "--server-side", "-f", "-"); err != nil {
		return fmt.Errorf("adding the service list: %w", err)
	}
	names, err := github.Client{Run: p.Run, Owner: p.Owner}.Services(ctx)
	if err != nil {
		return fmt.Errorf("reading the service list: %w", err)
	}
	if err := p.RefreshServiceList(ctx); err != nil {
		return fmt.Errorf("reading the service list: %w", err)
	}
	missing := names
	err = Wait(ctx, listLimit, pollEvery, func(ctx context.Context) bool {
		running, err := p.Applications(ctx)
		if err != nil {
			return false
		}
		missing = slices.DeleteFunc(slices.Clone(names), func(n string) bool { return slices.Contains(running, n) })
		return len(missing) == 0
	})
	if errors.Is(err, ErrWaited) {
		if reason := p.ServiceListProblem(ctx); reason != "" {
			return fmt.Errorf("reading the service list from %s/launchpad-state: %s", p.Owner, reason)
		}
		return fmt.Errorf("Argo CD did not start these services: %s", strings.Join(missing, ", "))
	}
	if err != nil {
		return err
	}
	for _, name := range names {
		if err := p.RetryIfFailed(ctx, name); err != nil {
			return fmt.Errorf("checking %s: %w", name, err)
		}
	}
	return nil
}

// ServiceListProblem returns why Argo CD cannot read the list, or "".
func (p Platform) ServiceListProblem(ctx context.Context) string {
	reason, err := p.kubectl(ctx, "", "get", "applicationset", "services", "-n", argoNamespace,
		"-o", `jsonpath={.status.conditions[?(@.type=="ErrorOccurred")]['status','message']}`)
	// The condition is always there, and says False while all is well.
	reason, isError := strings.CutPrefix(strings.TrimSpace(reason), "True ")
	if err != nil || !isError {
		return ""
	}
	return reason
}
