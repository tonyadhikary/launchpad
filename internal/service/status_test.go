package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/tonyadhikary/launchpad/internal/github"
)

func TestStatus(t *testing.T) {
	for reason, problem := range map[string]string{
		"":                           "",
		"Starting":                   "still starting",
		"ContainerCreating":          "still starting",
		"CrashLoopBackOff":           "keeps crashing",
		"Error":                      "keeps crashing",
		"Unhealthy":                  "/healthz",
		"ImagePullBackOff":           "image is missing",
		"ErrImagePull":               "image is missing",
		"CreateContainerConfigError": "CreateContainerConfigError",
		"NotApplied":                 "Argo CD",
	} {
		t.Run("new version "+reason, func(t *testing.T) {
			w := newWorld(t)
			w.release("demo-shop", "d2", reason)
			got, err := w.manager().Status(ctx, "demo-shop")
			if err != nil || len(got) != 1 {
				t.Fatalf("%+v, %v", got, err)
			}
			s := got[0]
			running := "d1"
			if reason == "" {
				running = "d2"
			}
			if s.Name != "demo-shop" || s.Running != running || s.Wanted != "d2" || s.Healthy != (reason == "") {
				t.Errorf("got %+v", s)
			}
			if !strings.Contains(s.Problem, problem) || (problem == "") != (s.Problem == "") {
				t.Errorf("problem %q", s.Problem)
			}
		})
	}
}

func TestStatusNothingRuns(t *testing.T) {
	w := newWorld(t)
	w.apps["demo-shop"] = ""
	w.broken["d1"] = "CrashLoopBackOff"
	got, err := w.manager().Status(ctx, "")
	if err != nil || len(got) != 1 || got[0].Running != "" || got[0].Healthy || !strings.Contains(got[0].Problem, "crashing") {
		t.Errorf("%+v, %v", got, err)
	}
}

// Without Argo Rollouts, both versions answer while the copies are replaced.
func TestStatusHalfUpdated(t *testing.T) {
	pods := []pod{{version: "d1", ready: true}, {version: "d2", ready: true}, {version: "d2"}}
	s := describe("demo-shop", "d2", pods, nil, nil)
	if s.Running != "d2" || s.Healthy || !strings.Contains(s.Problem, "still starting") {
		t.Errorf("got %+v", s)
	}
}

// Pods as kubectl prints them, in states that Kubernetes leaves behind or that
// say more than the main fields do.
func TestStatusOfUnusualPods(t *testing.T) {
	item := func(status string) string {
		return `{"metadata":{"labels":{"app.kubernetes.io/name":"demo-shop","rollouts-pod-template-hash":"h-d1"}},"spec":{"containers":[{"image":"ghcr.io/someone/demo-shop:d1"}]},"status":` + status + `}`
	}
	now := time.Now().Format(time.RFC3339)
	for name, tc := range map[string]struct {
		pods []string
		want string
	}{
		"evicted":          {[]string{`{"phase":"Failed","reason":"Evicted"}`}, ""},
		"evicted, stopped": {[]string{`{"phase":"Failed","containerStatuses":[{"ready":false,"state":{"terminated":{"reason":"Error"}}}]}`}, ""},
		"no memory": {[]string{`{"phase":"Pending","conditions":[{"type":"PodScheduled","status":"False","reason":"Unschedulable","message":"0/1 nodes are available: 1 Insufficient memory."}]}`},
			"not enough free memory"},
		"no room": {[]string{`{"phase":"Pending","conditions":[{"type":"PodScheduled","status":"False","reason":"Unschedulable","message":"0/1 nodes are available: 1 node(s) had a taint."}]}`},
			"had a taint"},
		"crash before start":              {[]string{`{"phase":"Running","containerStatuses":[{"state":{"waiting":{"reason":"CrashLoopBackOff"}}}]}`, `{"phase":"Pending"}`}, "keeps crashing"},
		"between crashes":                 {[]string{`{"phase":"Running","containerStatuses":[{"state":{"running":{"startedAt":"` + now + `"}},"lastState":{"terminated":{"reason":"Error"}}}]}`}, "keeps crashing"},
		"after a restart of the computer": {[]string{`{"phase":"Running","containerStatuses":[{"state":{"running":{"startedAt":"` + now + `"}},"lastState":{"terminated":{"reason":"Unknown"}}}]}`}, "still starting"},
		"out of memory":                   {[]string{`{"phase":"Running","containerStatuses":[{"state":{"waiting":{"reason":"CrashLoopBackOff"}},"lastState":{"terminated":{"reason":"OOMKilled"}}}]}`}, "more memory than it may"},
	} {
		w := newWorld(t)
		for _, p := range tc.pods {
			w.extra = append(w.extra, item(p))
		}
		got, err := w.manager().Status(ctx, "demo-shop")
		if err != nil || got[0].Healthy != (tc.want == "") || !strings.Contains(got[0].Problem, tc.want) {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
}

func TestStatusRefusedSettings(t *testing.T) {
	for _, reason := range []string{"", "NotApplied"} {
		w := newWorld(t)
		w.release("demo-shop", "d2", reason)
		w.refused = "failed exit status 1: Error: values don't meet the schema:\n- additional properties 'env' not allowed"
		got, err := w.manager().Status(ctx, "demo-shop")
		if err != nil || got[0].Healthy || !strings.Contains(got[0].Problem, "'env' not allowed") || strings.Contains(got[0].Problem, "harmless") || strings.Contains(got[0].Problem, "\n") {
			t.Errorf("%q: %+v, %v", reason, got, err)
		}
	}
}

func TestStatusExpiredToken(t *testing.T) {
	w := newWorld(t)
	w.release("demo-shop", "d2", "ImagePullBackOff")
	m := w.manager()
	m.CheckToken = func(context.Context) error { return github.ErrBadToken }
	got, err := m.Status(ctx, "demo-shop")
	if err != nil || !strings.Contains(got[0].Problem, "the GitHub token has expired. Run launchpad up --new-token") {
		t.Errorf("%+v, %v", got, err)
	}
}

func TestStatusRefuses(t *testing.T) {
	w := newWorld(t)
	if _, err := w.manager().Status(ctx, "nothing"); err == nil || !strings.Contains(err.Error(), "launchpad new nothing") {
		t.Errorf("unknown: %v", err)
	}
	w.off = true
	if _, err := w.manager().Status(ctx, ""); err == nil || !strings.Contains(err.Error(), "launchpad up") {
		t.Errorf("cluster off: %v", err)
	}
	if len(w.writes) > 0 {
		t.Errorf("wrote %q", w.writes)
	}
}

func TestStatusNoServices(t *testing.T) {
	w := newWorld(t)
	clear(w.repos["launchpad-state"].files)
	if got, err := w.manager().Status(ctx, ""); err != nil || len(got) != 0 {
		t.Errorf("%v, %v", got, err)
	}
}

func TestStatusSaysWhichServiceFailed(t *testing.T) {
	w := newWorld(t)
	delete(w.repos, "demo-shop")
	got, err := w.manager().Status(ctx, "")
	if err != nil || len(got) != 1 || !strings.Contains(got[0].Problem, github.ErrNotFound.Error()) {
		t.Errorf("%+v, %v", got, err)
	}
}
