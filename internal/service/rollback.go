package service

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"

	"github.com/tonyadhikary/launchpad/internal/github"
	"github.com/tonyadhikary/launchpad/internal/platform"
)

// accepted drops the versions that were rolled back from. The versions come
// oldest first, and one that appears again is one that was returned to.
func accepted(versions []string) []string {
	var kept []string
	for _, v := range versions {
		if i := slices.Index(kept, v); i >= 0 {
			kept = kept[:i+1]
		} else {
			kept = append(kept, v)
		}
	}
	return kept
}

// Previous is the version to go back to. It never returns to a version that
// was itself rolled back from.
func Previous(versions []string) (string, bool) {
	kept := accepted(versions)
	if len(kept) < 2 {
		return "", false
	}
	return kept[len(kept)-2], true
}

// target chooses the version to go back to. Git does not know which versions
// ever worked, but one that still runs did, and the cluster remembers which of
// the recent ones passed their checks.
func target(versions []string, now Status, passed map[string]bool) (string, bool) {
	kept := accepted(versions)
	if len(kept) > 0 && slices.Contains(kept[:len(kept)-1], now.Running) {
		return now.Running, true
	}
	returned := len(kept) > 0 && slices.Index(versions, now.Wanted) < len(versions)-1
	if returned && now.Running != now.Wanted && !now.failing {
		// An earlier rollback is still on its way.
		return now.Wanted, true
	}
	for i := len(kept) - 2; i >= 0; i-- {
		if ok, known := passed[kept[i]]; ok || !known {
			return kept[i], true
		}
	}
	return "", false
}

// Rollback goes back one version through Git, and waits until it runs.
func (m Manager) Rollback(ctx context.Context, name string) (from, to string, err error) {
	again := "launchpad rollback " + name
	if err := m.Platform.Ready(ctx); err != nil {
		return "", "", err
	}
	if _, there, err := m.registered(ctx, name); err != nil {
		return "", "", err
	} else if !there {
		return "", "", unknown(name)
	}
	file, err := m.GitHub.ReadFile(ctx, name, valuesFile)
	if err != nil {
		return "", "", step("reading the current version", again, err)
	}
	if from, err = github.Tag(file.Text); err != nil {
		return "", "", err
	}
	versions, err := m.GitHub.Versions(ctx, name)
	if err != nil {
		return "", "", step("reading the earlier versions", again, err)
	}
	arrived := errors.New("a new release arrived, nothing was changed. Look at launchpad status " + name + " first")
	if len(versions) > 0 && versions[len(versions)-1] != from {
		return from, "", arrived
	}
	pods, err := m.pods(ctx)
	if err != nil {
		return "", "", err
	}
	releases, err := m.releases(ctx)
	if err != nil {
		return "", "", err
	}
	rel := releases[name]
	var passed map[string]bool
	if rel != nil {
		passed = rel.passed
	}
	now := describe(name, from, pods[name], rel, func() string { return "" })
	if now.Settings {
		return from, "", fmt.Errorf("the newest release of %s changes only its settings, and rollback changes only the version. "+
			"Undo the last change of %s in https://github.com/%s/%s instead", name, valuesFile, m.GitHub.Owner, name)
	}
	to, ok := target(versions, now, passed)
	if !ok {
		if _, earlier := Previous(versions); earlier {
			return from, "", fmt.Errorf("every earlier version of %s was rejected by its checks, so nothing was changed", name)
		}
		return from, "", fmt.Errorf("there is no earlier version of %s to go back to", name)
	}
	if to != from {
		text, err := withTag(file.Text, to)
		if err != nil {
			return from, "", err
		}
		err = m.GitHub.WriteFile(ctx, name, valuesFile, "Roll back to "+to[:min(7, len(to))], text, file.SHA)
		if errors.Is(err, github.ErrConflict) {
			return from, "", arrived
		}
		if err != nil {
			return from, "", step("writing the version to Git", again, err)
		}
	}
	return from, to, m.waitFor(ctx, name, from, to)
}

// waitFor waits until the version runs, was rejected by its checks, or was
// replaced by a newer release.
func (m Manager) waitFor(ctx context.Context, name, from, version string) error {
	// Without this, Argo CD notices the change by itself within two minutes.
	_ = m.Platform.RefreshApp(ctx, name)
	var now Status
	problem, newer := "", ""
	err := platform.Wait(ctx, limits.live, every, func(ctx context.Context) bool {
		pods, err := m.pods(ctx)
		var releases map[string]*release
		if err == nil {
			releases, err = m.releases(ctx)
		}
		if err != nil {
			if ctx.Err() == nil {
				problem = err.Error()
			}
			return false
		}
		now = m.describe(ctx, name, version, pods[name], releases[name])
		problem = now.Problem
		if now.Healthy || now.Rejected != "" {
			return true
		}
		if rel := releases[name]; now.Releasing && rel.proven && rel.hash != "" {
			// If this fails, the version goes through the checks again.
			_ = m.Platform.Promote(ctx, name, rel.hash)
		}
		if tag, err := m.wanted(ctx, name); err == nil && tag != version && tag != from {
			newer = tag
		}
		return newer != ""
	})
	if newer != "" {
		return fmt.Errorf("the newer release %s arrived and replaces this rollback. Look at launchpad status %s", newer[:min(7, len(newer))], name)
	}
	further := ".\nTo go back further, run launchpad rollback " + name + " again"
	if err == nil && now.Rejected != "" {
		text := fmt.Sprintf("Git now names %s, but it was rejected: %s", version[:min(7, len(version))], now.Reason)
		if now.Running != "" {
			text += fmt.Sprintf(". %s keeps running", now.Running[:min(7, len(now.Running))])
		}
		return errors.New(text + further)
	}
	if errors.Is(err, platform.ErrWaited) {
		text := fmt.Sprintf("Git now names %s, but after %s it does not run: %s", version[:min(7, len(version))], limits.live.Round(time.Second), problem)
		if now.failing && !now.noImage {
			text += further
		}
		return errors.New(text)
	}
	return err
}

var tagLine = regexp.MustCompile(`(?m)^([ \t]+tag:[ \t]*)("[^"\n]*"|'[^'\n]*'|[^\s#]+)`)

// withTag changes the version and leaves the rest as its owner wrote it.
func withTag(text, version string) (string, error) {
	// Without quotes, a version made of digits would be read as a number.
	for _, v := range []string{version, `"` + version + `"`} {
		changed := tagLine.ReplaceAllString(text, "${1}"+v)
		if len(tagLine.FindAllString(text, -1)) == 1 {
			if got, err := github.Tag(changed); err == nil && got == version {
				return changed, nil
			}
		}
	}
	return "", errors.New("the line with image.tag was not found in " + valuesFile + ". Change it by hand to " + version)
}
