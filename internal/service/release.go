package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/tonyadhikary/launchpad/internal/cluster"
	"github.com/tonyadhikary/launchpad/internal/platform"
	"github.com/tonyadhikary/launchpad/internal/run"
)

// release is what Argo Rollouts knows about the newest version of a service.
type release struct {
	stable, newest string // versions
	hash           string // copies of the newest one carry it
	sameVersion    bool   // only the settings differ
	share          int    // percent of the traffic that the newest one gets
	waiting        bool   // for measurements
	rejected       bool
	reason         string // why it was rejected, as in Discord
	measured       bool   // the reason comes from a measurement, so nothing says it better
	done           bool
	proven         bool // exactly this, with its settings, worked before

	// passed holds the versions with checks in the cluster, and whether they
	// passed all of them.
	passed map[string]bool
}

const hashLabel = "rollouts-pod-template-hash"

// The steps, as the chart numbers them, and the traffic that they check.
var stepShare = map[string]string{"1": "10%", "3": "50%"}

const lastStep = "3"

type rolloutItem struct {
	Kind     string
	Metadata struct {
		Name                string
		Generation          int64
		CreationTimestamp   time.Time
		Labels, Annotations map[string]string
	}
	Spec struct {
		Template struct {
			Spec struct{ Containers []struct{ Image string } }
		}
	}
	Status struct {
		ObservedGeneration       json.RawMessage // a string for one kind, a number for another
		Abort                    bool
		Phase, Message           string
		CurrentPodHash, StableRS string
		Canary                   struct {
			Weights struct{ Canary struct{ Weight int } }
		}
		MetricResults []metricResult
	}
}

type metricResult struct {
	Name, Phase      string
	ConsecutiveError int
	Measurements     []struct{ Value string }
}

func (i rolloutItem) version() string {
	if len(i.Spec.Template.Spec.Containers) == 0 {
		return ""
	}
	return tagOf(i.Spec.Template.Spec.Containers[0].Image)
}

func tagOf(image string) string { return image[strings.LastIndex(image, ":")+1:] }

// releases describes the newest release of every service. It is nil when the
// cluster has no Argo Rollouts, because an older Launchpad set it up.
func (m Manager) releases(ctx context.Context) (map[string]*release, error) {
	out, err := m.Platform.Run.Run(ctx, run.Cmd{
		Name:    "kubectl",
		Args:    []string{"--context", cluster.Context, "get", "rollouts,replicasets,analysisruns", "-n", "services", "-o", "json"},
		Timeout: 10 * time.Second,
	})
	if err != nil {
		if strings.Contains(err.Error(), "doesn't have a resource type") {
			return nil, nil
		}
		return nil, fmt.Errorf("looking at the releases: %w", err)
	}
	var list struct{ Items []rolloutItem }
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		return nil, fmt.Errorf("looking at the releases: %w", err)
	}

	type key struct{ service, hash string }
	versions := map[key]string{}
	created := map[key]time.Time{}
	returned := map[key]bool{} // got all traffic from launchpad rollback
	runs := map[string][]rolloutItem{}
	for _, item := range list.Items {
		service := item.Metadata.Labels["app.kubernetes.io/name"]
		switch item.Kind {
		case "ReplicaSet":
			k := key{service, item.Metadata.Labels[hashLabel]}
			versions[k], created[k] = item.version(), item.Metadata.CreationTimestamp
			returned[k] = item.Metadata.Annotations[platform.ReturnedNote] == "true"
		case "AnalysisRun":
			runs[service] = append(runs[service], item)
		}
	}
	all := map[string]*release{}
	for _, item := range list.Items {
		if item.Kind != "Rollout" {
			continue
		}
		name, status := item.Metadata.Name, item.Status
		r := &release{newest: item.version(), hash: status.CurrentPodHash, stable: versions[key{name, status.StableRS}], passed: map[string]bool{}}
		all[name] = r
		for _, a := range runs[name] {
			if v := versions[key{name, a.Metadata.Labels[hashLabel]}]; v != "" {
				r.passed[v] = r.passed[v] || a.passedLastStep()
			}
		}
		for k, yes := range returned {
			if yes && k.service == name {
				r.passed[versions[k]] = true
			}
		}
		if r.stable != "" {
			r.passed[r.stable] = true
		}
		// Until Argo Rollouts has seen the newest settings, the rest is about
		// the release before.
		if strings.Trim(string(status.ObservedGeneration), `"`) != strconv.FormatInt(item.Metadata.Generation, 10) {
			r.hash = ""
			r.sameVersion = r.newest == r.stable
			continue
		}
		r.sameVersion = r.newest == r.stable && status.CurrentPodHash != status.StableRS
		r.done = status.CurrentPodHash == status.StableRS
		r.share = status.Canary.Weights.Canary.Weight
		r.rejected = status.Abort
		r.reason = status.Message
		newest, passed, judged := key{name, r.hash}, false, false
		for _, a := range runs[name] {
			if a.Metadata.Labels[hashLabel] != r.hash {
				continue
			}
			passed = passed || a.passedLastStep()
			const revision = "rollout.argoproj.io/revision"
			if a.Metadata.Annotations[revision] != item.Metadata.Annotations[revision] {
				judged = true
				continue
			}
			r.judge(a, item.Metadata.Annotations)
		}
		// Without earlier checks it is the first version, or from before there were any.
		older := created[newest].Before(created[key{name, status.StableRS}])
		r.proven = passed || returned[newest] || older && !judged
	}
	return all, nil
}

// passedLastStep is false for a run that was ended early, which counts as
// successful for Argo Rollouts.
func (i rolloutItem) passedLastStep() bool {
	return i.Metadata.Labels["step-index"] == lastStep && i.Status.Phase == "Successful" && i.Status.Message != "Run Terminated"
}

// judge reads why a run failed, or what it waits for.
func (r *release) judge(a rolloutItem, limits map[string]string) {
	share := stepShare[a.Metadata.Labels["step-index"]]
	if a.Status.Phase == "Error" {
		r.reason, r.measured = "its checks could not run: "+a.Status.Message, true
	}
	for _, m := range a.Status.MetricResults {
		if a.Status.Phase == "Running" && share != "" && m.ConsecutiveError >= 2 {
			r.waiting = true
		}
		if a.Status.Phase != "Failed" || m.Phase != "Failed" {
			continue
		}
		value := 0.0
		if n := len(m.Measurements); n > 0 {
			value, _ = strconv.ParseFloat(strings.Trim(m.Measurements[n-1].Value, "[]"), 64)
		}
		switch m.Name {
		case "failures":
			r.measured = true
			limit, _ := strconv.ParseFloat(limits["launchpad-max-failures"], 64)
			r.reason = fmt.Sprintf("%.0f%% of requests failed while it had %s of the traffic. The limit is %.3g%%", value*100, share, limit*100)
		case "slowness":
			r.measured = true
			r.reason = fmt.Sprintf("more than 5%% of requests took longer than %s seconds while it had %s of the traffic", limits["launchpad-max-seconds"], share)
		case "page":
			if r.measured {
				continue // the other checks say more
			}
			r.measured = true
			limit, _ := strconv.ParseFloat(limits["launchpad-max-failures"], 64)
			r.reason = fmt.Sprintf("%.0f%% of the requests to one page failed while it had %s of the traffic. The limit is %.3g%%", value*100, share, limit*100)
		case "answering":
			r.measured = true
			r.reason = "it reported no finished request for a minute"
		case "running":
			r.reason = "it did not start, or it stopped"
		}
	}
}
