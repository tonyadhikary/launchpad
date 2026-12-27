package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/tonyadhikary/launchpad/internal/github"
	"github.com/tonyadhikary/launchpad/internal/platform"
	"github.com/tonyadhikary/launchpad/template"
)

// New creates a service and waits until it answers. Every step first looks
// whether it is already done, so running it again continues.
func (m Manager) New(ctx context.Context, name string) error {
	if err := CheckName(name); err != nil {
		return err
	}
	again := "launchpad new " + name
	exists, err := m.checkNew(ctx, name)
	if err != nil {
		return step("checking what is there", again, err)
	}
	repo := m.GitHub.Owner + "/" + name
	if !exists {
		if !m.Confirm(fmt.Sprintf("This creates the PUBLIC repository %s. Continue?", repo)) {
			return ErrDeclined
		}
		if err := m.GitHub.CreateRepository(ctx, name); err != nil {
			return step("creating the repository", again, err)
		}
	}
	m.Say("✓ Repository created: https://github.com/" + repo)

	added, err := m.addCode(ctx, name)
	if err != nil {
		return step("adding the code", again, err)
	}
	m.Say("✓ Tests, image build and security scan set up")

	m.Say("  Waiting for the first build, which takes about two minutes...")
	version, err := m.firstBuild(ctx, name, !added)
	if err != nil {
		return step("the first build", again, err)
	}
	m.Say("✓ Tested, scanned and built")

	if err := m.register(ctx, name); err != nil {
		return step("adding it to the list of services", again, err)
	}
	if err := m.waitLive(ctx, name, version); err != nil {
		return step("starting it", again, err)
	}
	m.Say("✓ Deployed to the local cluster, with a dashboard and alerts")
	m.Say(fmt.Sprintf("\nLive at %s\nTo work on it: git clone https://github.com/%s.git", Address(name), repo))
	return nil
}

// checkNew refuses before anything is changed.
func (m Manager) checkNew(ctx context.Context, name string) (exists bool, err error) {
	if err := m.Platform.Ready(ctx); err != nil {
		return false, refusal{err}
	}
	if err := m.CheckToken(ctx); err != nil {
		return false, refusal{err}
	}
	if _, _, err := m.registered(ctx, name); err != nil {
		return false, err
	}
	repo, err := m.GitHub.Repository(ctx, name)
	if errors.Is(err, github.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !repo.Ours {
		return true, refuse("you already have a repository %s, which Launchpad did not create. Choose another name", name)
	}
	if repo.Archived {
		return true, refuse("%s was deleted earlier. Archived services keep their name, so choose another one", name)
	}
	return true, nil
}

// addCode reports whether it had to add anything.
func (m Manager) addCode(ctx context.Context, name string) (added bool, err error) {
	_, err = m.GitHub.ReadFile(ctx, name, valuesFile)
	if !errors.Is(err, github.ErrNotFound) {
		return false, err
	}
	workflow, err := m.GitHub.CommitOf(ctx, "launchpad", m.Release)
	if err != nil {
		return false, fmt.Errorf("looking for the tag %s in your copy of launchpad: %w", m.Release, err)
	}
	files, err := template.Render("python", template.Values{Name: name, Owner: m.GitHub.Owner, WorkflowRef: workflow})
	if err != nil {
		return false, err
	}
	return true, m.GitHub.CommitFiles(ctx, name, "Create "+name+" from the python template", files)
}

// firstBuild waits until the workflow has written a version, and returns it.
// With retry, a build that has already failed is started again, once.
func (m Manager) firstBuild(ctx context.Context, name string, retry bool) (string, error) {
	actions := fmt.Sprintf("https://github.com/%s/%s/actions", m.GitHub.Owner, name)
	started := time.Now()
	var version string
	var ignoreUntil time.Time
	check := func(ctx context.Context) (done bool, err error) {
		file, err := m.GitHub.ReadFile(ctx, name, valuesFile)
		if err != nil {
			return false, err
		}
		if version, err = github.Tag(file.Text); err != nil || version != "" {
			return true, err
		}
		build, err := m.GitHub.LatestBuild(ctx, name)
		if err != nil && !errors.Is(err, github.ErrNotFound) {
			return false, err
		}
		switch {
		case build == nil:
			if time.Since(started) > limits.noBuild {
				return true, fmt.Errorf("GitHub did not start a build. Look at %s", actions)
			}
			return false, nil
		case build.Status != "completed" || build.Conclusion == "success":
			ignoreUntil = time.Time{}
		case retry:
			// GitHub shows the old result for a moment after a new start.
			ignoreUntil = time.Now().Add(6 * every)
			err = m.GitHub.RetryBuild(ctx, name, build.ID)
		case time.Now().After(ignoreUntil):
			return true, fmt.Errorf("the build ended with %q. See why at %s", build.Conclusion, build.URL)
		}
		retry = false
		return false, err
	}
	var problem error
	err := platform.Wait(ctx, limits.build, every, func(ctx context.Context) bool {
		done, err := check(ctx)
		if ctx.Err() == nil {
			problem = err
		}
		// One lost answer is no reason to give up on a long build.
		return done || err != nil && !errors.Is(err, github.ErrUnreachable)
	})
	switch {
	case ctx.Err() != nil:
		return "", ctx.Err()
	case problem != nil:
		return "", problem
	case errors.Is(err, platform.ErrWaited):
		return "", fmt.Errorf("it is not finished after %s. Look at %s", limits.build, actions)
	}
	return version, err
}

func (m Manager) register(ctx context.Context, name string) error {
	_, there, err := m.registered(ctx, name)
	if err != nil || there {
		return err
	}
	return m.GitHub.WriteFile(ctx, github.StateRepo, entryPath(name), "Add "+name, entry(m.GitHub.Owner, name), "")
}

func (m Manager) waitLive(ctx context.Context, name, version string) error {
	if err := m.Platform.RefreshServiceList(ctx); err != nil {
		return err
	}
	if err := m.Platform.WaitForApp(ctx, name, limits.live); err != nil {
		return err
	}
	last := errors.New("no answer yet")
	err := platform.Wait(ctx, limits.live, every, func(ctx context.Context) bool {
		// A page that was changed since may not mention its version.
		got, err := m.Get(ctx, name)
		if err != nil {
			last = err
			return false
		}
		last = fmt.Errorf("it still runs %s", got)
		return got == "" || got == version
	})
	if errors.Is(err, platform.ErrWaited) {
		return fmt.Errorf("%s does not answer as expected: %w", Address(name), last)
	}
	return err
}
