package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/tonyadhikary/launchpad/internal/cluster"
	"github.com/tonyadhikary/launchpad/internal/github"
	"github.com/tonyadhikary/launchpad/internal/run"
)

// Status compares what Git asks for with what runs.
type Status struct {
	Name, Running, Wanted string // full versions, "" when there is none
	Healthy               bool   // Wanted runs, or it was rejected and the version before it runs
	Problem               string // why not
	Releasing             bool   // Wanted gets more traffic step by step, and Problem says how much
	Rejected, Reason      string // the version that was undone, and why
	Settings              bool   // the release changes only settings, not the version

	failing bool // Wanted was tried and does not work, rather than being on its way
	noImage bool // because its image cannot be downloaded
}

// pod is one copy of a service.
type pod struct {
	version string
	hash    string // the release that it belongs to
	ready   bool
	problem string
	noImage bool // the image could not be downloaded
}

// Status describes one service, or every service when the name is empty.
func (m Manager) Status(ctx context.Context, name string) ([]Status, error) {
	if err := m.Platform.Ready(ctx); err != nil {
		return nil, err
	}
	names, err := m.GitHub.Services(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading the list of services: %w", err)
	}
	if name != "" {
		if !slices.Contains(names, name) {
			return nil, unknown(name)
		}
		names = []string{name}
	}
	if len(names) == 0 {
		return nil, nil
	}
	pods, err := m.pods(ctx)
	if err != nil {
		return nil, err
	}
	releases, err := m.releases(ctx)
	if err != nil {
		return nil, err
	}
	if releases == nil {
		m.Say("This cluster cannot check new versions yet. Run launchpad up to add that.\n")
	}
	var all []Status
	for _, n := range names {
		wanted, err := m.wanted(ctx, n)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		s := m.describe(ctx, n, wanted, pods[n], releases[n])
		if err != nil {
			s.Healthy, s.Problem = false, "its version in Git cannot be read: "+err.Error()
		}
		all = append(all, s)
	}
	return all, nil
}

func unknown(name string) error {
	return fmt.Errorf("there is no service %s. launchpad status lists all of them, and launchpad new %s creates it", name, name)
}

func (m Manager) wanted(ctx context.Context, name string) (string, error) {
	file, err := m.GitHub.ReadFile(ctx, name, valuesFile)
	if err != nil {
		return "", err
	}
	return github.Tag(file.Text)
}

// describe also asks Argo CD, which knows why there may be no pod at all.
func (m Manager) describe(ctx context.Context, name, wanted string, pods []pod, rel *release) Status {
	s := describe(name, wanted, pods, rel, func() string { return m.whyNoImage(ctx) })
	started := slices.ContainsFunc(pods, func(p pod) bool { return p.version == wanted })
	if rel != nil {
		started = rel.newest == wanted
	}
	if wanted != "" && (s.Healthy || !started) {
		if why := m.Platform.Refusal(ctx, name); why != "" {
			s.Healthy, s.failing = false, !started
			s.Problem = "Argo CD cannot use its settings: " + why
		}
	}
	return s
}

// describe does without a release in a cluster that has no Argo Rollouts.
func describe(name, wanted string, pods []pod, rel *release, whyNoImage func() string) Status {
	s := Status{Name: name, Wanted: wanted}
	started, others, oldProblem := false, false, "it is still starting"
	for _, p := range pods {
		isNew := p.version == wanted
		if rel != nil {
			isNew = isNew && rel.newest == wanted && p.hash == rel.hash
		}
		if !isNew {
			others = others || p.ready
			if p.problem != "" {
				oldProblem = p.problem
			}
			if p.ready && s.Running == "" {
				s.Running = p.version
			}
			continue
		}
		started = true
		if p.ready {
			s.Running = wanted
			continue
		}
		if s.failing {
			continue // a copy that merely starts does not hide one that fails
		}
		s.Problem = p.problem
		s.failing = p.problem != "" || p.noImage
		s.noImage = p.noImage
		if p.noImage {
			s.Problem = whyNoImage()
		}
		if s.Problem == "" {
			s.Problem = "it is still starting"
		}
	}
	switch {
	case wanted == "":
		s.Problem = "it has no version yet. Run launchpad new " + name + " to continue"
	case rel != nil && rel.newest != wanted:
		s.Problem = "Argo CD has not started it yet"
	case rel != nil && rel.rejected:
		s.Rejected, s.Settings, s.Reason = wanted, rel.sameVersion, rel.reason
		if s.failing && !rel.measured {
			s.Reason = s.Problem
		}
		s.Problem, s.failing = "", true
		s.Running = ""
		if others {
			s.Running = rel.stable
		} else {
			s.Problem = oldProblem
		}
	case rel != nil && !rel.done && rel.stable != "":
		s.Releasing, s.Settings = true, rel.sameVersion
		if others {
			s.Running = rel.stable
		}
		switch {
		case s.failing:
		case rel.waiting:
			s.Problem = fmt.Sprintf("waiting at %d%%, because Prometheus gives no measurements", rel.share)
		case rel.share > 0:
			s.Problem = fmt.Sprintf("%d%% of the traffic", rel.share)
		default:
			s.Problem = "it is still starting"
		}
	case rel != nil && (!started || !rel.done) && s.Problem == "":
		s.Problem = "it is still starting"
	case rel != nil:
		// Old copies stay for half a minute after a release.
	case !started:
		s.Problem = "Argo CD has not started it yet"
	case others && s.Problem == "":
		s.Problem = "it is replacing the old version"
	}
	s.Healthy = s.Problem == ""
	return s
}

func (m Manager) whyNoImage(ctx context.Context) string {
	err := m.CheckToken(ctx)
	switch {
	case errors.Is(err, github.ErrBadToken):
		return "the GitHub token has expired. Run launchpad up --new-token"
	case err != nil:
		return "its image cannot be downloaded: " + err.Error()
	}
	return "its image is missing or cannot be downloaded"
}

// pods lists the copies of every service.
func (m Manager) pods(ctx context.Context) (map[string][]pod, error) {
	out, err := m.Platform.Run.Run(ctx, run.Cmd{
		Name:    "kubectl",
		Args:    []string{"--context", cluster.Context, "get", "pods", "-n", "services", "-o", "json"},
		Timeout: 10 * time.Second,
	})
	if err != nil {
		return nil, fmt.Errorf("looking at what runs: %w", err)
	}
	var list struct {
		Items []struct {
			Metadata struct {
				Labels            map[string]string
				DeletionTimestamp string
			}
			Spec   struct{ Containers []struct{ Image string } }
			Status struct {
				Phase      string
				Conditions []struct{ Reason, Message string }

				ContainerStatuses []struct {
					Ready     bool
					LastState struct{ Terminated *struct{ Reason string } }
					State     struct {
						Waiting    *struct{ Reason string }
						Terminated *struct{ Reason string }
						Running    *struct{ StartedAt time.Time }
					}
				}
			}
		}
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		return nil, fmt.Errorf("looking at what runs: %w", err)
	}
	all := map[string][]pod{}
	for _, item := range list.Items {
		if item.Metadata.DeletionTimestamp != "" || len(item.Spec.Containers) == 0 {
			continue
		}
		// Kubernetes keeps pods that it stopped, for example for lack of memory,
		// beside the ones that replaced them.
		if item.Status.Phase == "Failed" || item.Status.Phase == "Succeeded" {
			continue
		}
		image := item.Spec.Containers[0].Image
		p := pod{version: tagOf(image), hash: item.Metadata.Labels[hashLabel]}
		if len(item.Status.ContainerStatuses) > 0 {
			c := item.Status.ContainerStatuses[0]
			p.ready = c.Ready
			stopped := c.State.Terminated
			// After a restart of the computer the reason is Unknown.
			if last := c.LastState.Terminated; stopped == nil && last != nil && last.Reason != "Unknown" {
				stopped = last
			}
			switch {
			case stopped != nil && stopped.Reason == "OOMKilled":
				p.problem = "it is stopped again and again, because it uses more memory than it may"
			case stopped != nil:
				p.problem = "it keeps crashing after it starts"
			case c.State.Waiting != nil:
				p.problem, p.noImage = explain(c.State.Waiting.Reason)
			case c.State.Running != nil && time.Since(c.State.Running.StartedAt) > 30*time.Second:
				p.problem = "it runs, but its health check /healthz fails"
			}
		}
		for _, c := range item.Status.Conditions {
			if c.Reason == "Unschedulable" {
				p.problem = "the cluster has no room for it: " + c.Message
				if strings.Contains(c.Message, "Insufficient memory") {
					p.problem = "the cluster has not enough free memory for it"
				}
			}
		}
		name := item.Metadata.Labels["app.kubernetes.io/name"]
		all[name] = append(all[name], p)
	}
	return all, nil
}

func explain(reason string) (problem string, noImage bool) {
	switch reason {
	case "ErrImagePull", "ImagePullBackOff":
		return "", true
	case "CrashLoopBackOff":
		return "it keeps crashing after it starts", false
	case "", "ContainerCreating", "PodInitializing":
		return "", false
	}
	return "it cannot start: " + reason, false
}
