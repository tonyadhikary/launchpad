package service

import (
	"context"
	"strings"
	"testing"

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

// While one of two copies has moved to the new version, both answer.
func TestStatusHalfUpdated(t *testing.T) {
	pods := []pod{{version: "d1", ready: true}, {version: "d2", ready: true}, {version: "d2"}}
	s := describe("demo-shop", "d2", pods, nil)
	if s.Running != "d2" || s.Healthy || !strings.Contains(s.Problem, "still starting") {
		t.Errorf("got %+v", s)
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
