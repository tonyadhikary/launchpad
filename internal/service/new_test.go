package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/tonyadhikary/launchpad/internal/github"
	"github.com/tonyadhikary/launchpad/internal/run"
)

const shop = "payments-api"

// finished checks that the service exists exactly once and runs.
func (w *world) finished(t *testing.T, name string) {
	t.Helper()
	repo := w.repos[name]
	if repo == nil {
		t.Fatal("no repository")
	}
	if want := []string{"Initial commit", "Create " + name + " from the python template"}; !slices.Equal(repo.commits, want) {
		t.Errorf("commits %q", repo.commits)
	}
	if got := w.repos["launchpad-state"].files["services/"+name+".yaml"]; got != entry("someone", name) {
		t.Errorf("entry %q", got)
	}
	if got := w.repos["launchpad-state"].commits; !slices.Equal(got, []string{"Add " + name}) {
		t.Errorf("state commits %q", got)
	}
	if w.apps[name] != "v1" || w.apps["demo-shop"] != "d1" {
		t.Errorf("running: %v", w.apps)
	}
}

func TestNew(t *testing.T) {
	w := newWorld(t)
	var said []string
	m := w.manager()
	m.Say = func(s string) { said = append(said, s) }
	if err := m.New(ctx, shop); err != nil {
		t.Fatal(err)
	}
	w.finished(t, shop)
	want := []string{"POST user/repos", "POST graphql", "PUT repos/someone/launchpad-state/contents/services/payments-api.yaml"}
	if !slices.Equal(w.writes, want) {
		t.Errorf("wrote %q", w.writes)
	}
	if workflow := w.repos[shop].files[".github/workflows/deploy.yml"]; !strings.Contains(workflow, "someone/launchpad/.github/workflows/service.yml@"+strings.Repeat("c", 40)) {
		t.Error("the workflow is not pinned to a commit")
	}
	if text := strings.Join(said, "\n"); !strings.Contains(text, "Repository created") || !strings.Contains(text, "Live") {
		t.Errorf("said %q", said)
	}
}

// Every single call fails once, before its work or after it. The second run
// must finish without doing anything twice.
func TestNewRecoversFromEveryFailure(t *testing.T) {
	probe := newWorld(t)
	if err := probe.manager().New(ctx, shop); err != nil {
		t.Fatal(err)
	}
	total := len(probe.calls)
	if total < 12 {
		t.Fatalf("only %d calls, so this test proves little", total)
	}
	stopped := 0
	for n := 1; n <= total; n++ {
		for _, late := range []bool{false, true} {
			t.Run(fmt.Sprintf("call %d late %v", n, late), func(t *testing.T) {
				w := newWorld(t)
				w.failAt, w.tooLate = n, late
				err := w.manager().New(ctx, shop)
				if err != nil {
					stopped++
					if !strings.Contains(err.Error(), "launchpad new "+shop) && !strings.Contains(err.Error(), "Run launchpad up") {
						t.Errorf("does not say what to do next: %v", err)
					}
				}
				w.failAt = 0
				if err := w.manager().New(ctx, shop); err != nil {
					t.Fatalf("second run after %q: %v", w.calls[n-1], err)
				}
				w.finished(t, shop)
			})
		}
	}
	if stopped < 10 {
		t.Errorf("only %d first runs stopped", stopped)
	}
}

func TestNewRefuses(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*world)
		want   string
	}{
		"other repository": {func(w *world) { w.repos[shop] = &fakeRepo{description: "My bank project"} }, "another name"},
		"archived":         {func(w *world) { w.repos[shop] = &fakeRepo{description: github.Marker, archived: true} }, "keep their name"},
		"entry of other repository": {func(w *world) {
			w.repos["launchpad-state"].files["services/"+shop+".yaml"] = entry("stranger", shop)
		}, "stranger"},
		"cluster off": {func(w *world) { w.off = true }, "launchpad up"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			tc.change(w)
			err := w.manager().New(ctx, shop)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v", err)
			}
			if err != nil && strings.Contains(err.Error(), "again to continue") {
				t.Errorf("trying again would not help: %v", err)
			}
			if len(w.writes) > 0 {
				t.Errorf("wrote %q", w.writes)
			}
		})
	}
}

func TestNewNeedsValidNameAndToken(t *testing.T) {
	w := newWorld(t)
	if err := w.manager().New(ctx, "grafana"); err == nil || len(w.calls) > 0 {
		t.Errorf("%v, %d calls", err, len(w.calls))
	}
	m := w.manager()
	m.CheckToken = func(context.Context) error { return github.ErrBadToken }
	if err := m.New(ctx, shop); !errors.Is(err, github.ErrBadToken) || len(w.writes) > 0 {
		t.Errorf("%v, wrote %q", err, w.writes)
	}
}

func TestNewFailedBuild(t *testing.T) {
	w := newWorld(t)
	w.repos[shop] = nil
	delete(w.repos, shop)
	fail := func(line string) {
		if r := w.repos[shop]; r != nil && r.retries == 0 && r.build == "running" {
			r.buildFails = 1
		}
	}
	w.before = fail
	err := w.manager().New(ctx, shop)
	if err == nil || !strings.Contains(err.Error(), "https://github.com/build/1") {
		t.Fatalf("got %v", err)
	}
	if w.repos["launchpad-state"].files["services/"+shop+".yaml"] != "" {
		t.Error("registered a service without an image")
	}
	if err := w.manager().New(ctx, shop); err != nil {
		t.Fatal(err)
	}
	if got := w.repos[shop].retries; got != 1 {
		t.Errorf("started the build again %d times", got)
	}
	w.finished(t, shop)
}

// The build takes minutes, so one lost answer must not end the command.
func TestNewSurvivesLostAnswersWhileBuilding(t *testing.T) {
	for _, text := range []string{"gh: Bad Gateway (HTTP 502)", "read tcp 10.0.0.1: wsarecv: An existing connection was forcibly closed"} {
		w := newWorld(t)
		m := w.manager()
		lost := 0
		m.GitHub.Run = runnerFunc(func(c run.Cmd) (string, error) {
			if strings.Contains(strings.Join(c.Args, " "), "/runs?") && lost == 0 {
				lost++
				return "", errors.New(text)
			}
			return w.Run(ctx, c)
		})
		if err := m.New(ctx, shop); err != nil || lost != 1 {
			t.Errorf("%s: %v", text, err)
		}
	}
}

type runnerFunc func(run.Cmd) (string, error)

func (f runnerFunc) Has(string) bool                                  { return true }
func (f runnerFunc) Run(_ context.Context, c run.Cmd) (string, error) { return f(c) }

func TestNewNoBuildStarts(t *testing.T) {
	w := newWorld(t)
	w.before = func(string) {
		if r := w.repos[shop]; r != nil {
			r.build = ""
		}
	}
	err := w.manager().New(ctx, shop)
	if err == nil || !strings.Contains(err.Error(), "https://github.com/someone/payments-api/actions") {
		t.Errorf("got %v", err)
	}
}

func TestNewAsksOnce(t *testing.T) {
	w := newWorld(t)
	m := w.manager()
	var questions []string
	m.Confirm = func(q string) bool { questions = append(questions, q); return false }
	if err := m.New(ctx, shop); !errors.Is(err, ErrDeclined) || len(w.writes) > 0 {
		t.Errorf("%v, wrote %q", err, w.writes)
	}
	if len(questions) != 1 || !strings.Contains(questions[0], "PUBLIC repository someone/payments-api") {
		t.Errorf("asked %q", questions)
	}
	// Continuing needs no second yes.
	w.failAt = len(w.calls) + 8
	yes := w.manager()
	_ = yes.New(ctx, shop)
	if w.repos[shop] == nil {
		t.Fatal("stopped too early for this test")
	}
	w.failAt = 0
	if err := m.New(ctx, shop); err != nil || len(questions) != 1 {
		t.Errorf("%v, asked %d times", err, len(questions))
	}
}

func TestNewStopsOnCtrlC(t *testing.T) {
	w := newWorld(t)
	limited, cancel := context.WithCancel(ctx)
	w.before = func(line string) {
		if strings.HasSuffix(line, "/runs?branch=main&per_page=1") {
			cancel()
		}
	}
	if err := w.manager().New(limited, shop); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
}
