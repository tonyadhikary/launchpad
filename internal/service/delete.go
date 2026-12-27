package service

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/tonyadhikary/launchpad/internal/github"
	"github.com/tonyadhikary/launchpad/internal/platform"
)

// Delete stops a service and archives its repository. It never deletes code.
// Every step first looks whether it is already done.
func (m Manager) Delete(ctx context.Context, name string) error {
	if err := CheckName(name); err != nil {
		return err
	}
	again := "launchpad delete " + name
	file, listed, err := m.registered(ctx, name)
	if err != nil {
		return err
	}
	repo, err := m.GitHub.Repository(ctx, name)
	exists := !errors.Is(err, github.ErrNotFound)
	if err != nil && exists {
		return step("looking at the repository", again, err)
	}
	// An archived repository may be the rest of an interrupted delete.
	if !listed && !(exists && (repo.Ours || repo.Archived)) {
		return fmt.Errorf("there is no service %s. launchpad status lists all of them", name)
	}
	full := m.GitHub.Owner + "/" + name
	archive := exists && !repo.Archived
	if listed || archive {
		if !m.Confirm(fmt.Sprintf("This stops %s and archives %s. The code stays, and the name stays taken. Continue?", name, full)) {
			return ErrDeclined
		}
	}

	// The repository goes first. Until the end, the entry in the list proves
	// that it is a service, so that an interrupted delete can be continued.
	if archive {
		if err := m.GitHub.Archive(ctx, name); err != nil {
			return step("archiving the repository", again, err)
		}
	}
	if exists {
		m.Say("✓ Repository archived: https://github.com/" + full)
	}
	if listed {
		if err := m.GitHub.DeleteFile(ctx, github.StateRepo, entryPath(name), "Remove "+name, file.SHA); err != nil {
			return step("removing it from the list of services", again, err)
		}
	}
	m.Say("✓ Removed from the list of services")

	// Without a cluster nothing runs now, and launchpad up reads the list again.
	if m.Platform.Ready(ctx) != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		m.Say("  The cluster is not running. The next launchpad up stops the service for good")
	} else {
		if err := m.waitGone(ctx, name); err != nil {
			return step("stopping it", again, err)
		}
		m.Say("✓ Stopped")
	}
	return nil
}

func (m Manager) waitGone(ctx context.Context, name string) error {
	if err := m.Platform.RefreshServiceList(ctx); err != nil {
		return err
	}
	last := errors.New("it still runs")
	err := platform.Wait(ctx, limits.live, every, func(ctx context.Context) bool {
		running, err := m.Platform.Applications(ctx)
		if err != nil {
			if ctx.Err() == nil {
				last = err
			}
			return false
		}
		return !slices.Contains(running, name)
	})
	if errors.Is(err, platform.ErrWaited) {
		return fmt.Errorf("it was not gone after %s: %w", limits.live, last)
	}
	return err
}
