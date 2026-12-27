package service

import (
	"errors"
	"strings"
	"testing"

	"github.com/tonyadhikary/launchpad/internal/github"
)

func TestPrevious(t *testing.T) {
	for history, want := range map[string]string{
		"":          "",
		"A":         "",
		"A B":       "A",
		"A B A":     "", // B was rejected, and nothing comes before A
		"A B A C":   "A",
		"A A B":     "A",
		"A B C B":   "A",
		"A B C B D": "B",
	} {
		got, ok := Previous(strings.Fields(history))
		if got != want || ok != (want != "") {
			t.Errorf("%q: got %q, %v", history, got, ok)
		}
	}
}

// history releases versions one after another. A version with a ! never starts.
func history(t *testing.T, versions string) *world {
	w := newWorld(t)
	for i, v := range strings.Fields(versions) {
		tag, broken := strings.CutSuffix(v, "!")
		if i == 0 {
			w.repos["demo-shop"].files["deploy/values.yaml"] = "# mine\nname: demo-shop\nimage:\n  repository: r\n  tag: " + tag + " # written by the workflow\nport: 1\n"
			w.repos["demo-shop"].tags = []string{tag}
			w.apps["demo-shop"] = tag
			continue
		}
		reason := ""
		if broken {
			reason = "CrashLoopBackOff"
		}
		w.release("demo-shop", tag, reason)
	}
	return w
}

func TestRollback(t *testing.T) {
	const a, b = "aaaaaaa1111", "bbbbbbb2222"
	w := history(t, a+" "+b)
	from, to, err := w.manager().Rollback(ctx, "demo-shop")
	if err != nil || from != b || to != a {
		t.Fatalf("%s to %s, %v", from, to, err)
	}
	repo := w.repos["demo-shop"]
	if got, want := repo.files["deploy/values.yaml"], "# mine\nname: demo-shop\nimage:\n  repository: r\n  tag: "+a+" # written by the workflow\nport: 1\n"; got != want {
		t.Errorf("file is now\n%s", got)
	}
	if len(repo.commits) != 1 || repo.commits[0] != "Roll back to aaaaaaa" {
		t.Errorf("commits %q", repo.commits)
	}
	if w.apps["demo-shop"] != a {
		t.Errorf("runs %s", w.apps["demo-shop"])
	}
}

func TestRollbackAfterStuckReleases(t *testing.T) {
	for versions, want := range map[string]string{
		"A B!":     "A",
		"A B! C!":  "A", // B is the previous one, but it never worked
		"A B C! D": "C", // C was replaced. Rolling back again moves on to B
	} {
		if _, to, err := history(t, versions).manager().Rollback(ctx, "demo-shop"); versions != "A B C! D" && (err != nil || to != want) || to != want {
			t.Errorf("%s: went to %s, %v", versions, to, err)
		}
	}
}

func TestRollbackTwice(t *testing.T) {
	w := history(t, "A B C! D")
	_, _, err := w.manager().Rollback(ctx, "demo-shop")
	if err == nil || !strings.Contains(err.Error(), "crashing") {
		t.Errorf("C does not start, but got %v", err)
	}
	if _, to, err := w.manager().Rollback(ctx, "demo-shop"); err != nil || to != "B" {
		t.Errorf("went to %s, %v", to, err)
	}
}

// The connection was lost after the first rollback, so the person tries again.
func TestRollbackAgainWhileOnItsWay(t *testing.T) {
	w := history(t, "A B C")
	w.repos["demo-shop"].setTag("B") // C still runs
	if _, to, err := w.manager().Rollback(ctx, "demo-shop"); err != nil || to != "B" || len(w.writes) > 0 {
		t.Errorf("went to %s, %v, wrote %q", to, err, w.writes)
	}
}

func TestWithTag(t *testing.T) {
	for text, want := range map[string]string{
		"image:\n  tag: a\n":             "image:\n  tag: 1234567\n",
		"image:\n  tag: \"\" # by x\n":   "image:\n  tag: \"1234567\" # by x\n",
		"image: {tag: a}\n":              "",
		"image:\n  tag: a\nb:\n  tag: c": "",
	} {
		got, err := withTag(text, "1234567")
		if want == "" && err == nil {
			t.Errorf("%q: got %q", text, got)
		}
		if want != "" {
			if tag, _ := github.Tag(got); err != nil || tag != "1234567" {
				t.Errorf("%q: got %q, %v", text, got, err)
			}
		}
	}
}

func TestRollbackNothingEarlier(t *testing.T) {
	for _, versions := range []string{"A", "A B A"} {
		w := history(t, versions)
		_, _, err := w.manager().Rollback(ctx, "demo-shop")
		if err == nil || !strings.Contains(err.Error(), "no earlier version") || len(w.writes) > 0 {
			t.Errorf("%s: %v, wrote %q", versions, err, w.writes)
		}
	}
}

func TestRollbackDuringRelease(t *testing.T) {
	w := history(t, "A B")
	w.before = func(line string) {
		if strings.Contains(line, "PUT") {
			w.before = nil
			w.release("demo-shop", "C", "")
		}
	}
	_, _, err := w.manager().Rollback(ctx, "demo-shop")
	if err == nil || !strings.Contains(err.Error(), "a new release arrived, nothing was changed") {
		t.Errorf("got %v", err)
	}
	if w.apps["demo-shop"] != "C" {
		t.Errorf("runs %s", w.apps["demo-shop"])
	}
}

// Every call fails once. The second run ends at A, and never goes back to B.
func TestRollbackRecoversFromEveryFailure(t *testing.T) {
	probe := history(t, "A B")
	if _, _, err := probe.manager().Rollback(ctx, "demo-shop"); err != nil {
		t.Fatal(err)
	}
	if len(probe.calls) < 6 {
		t.Fatalf("only %d calls, so this test proves little", len(probe.calls))
	}
	for n := 1; n <= len(probe.calls); n++ {
		for _, late := range []bool{false, true} {
			w := history(t, "A B")
			w.failAt, w.tooLate = n, late
			_, _, first := w.manager().Rollback(ctx, "demo-shop")
			w.failAt = 0
			if first != nil {
				_, _, second := w.manager().Rollback(ctx, "demo-shop")
				done := second != nil && strings.Contains(second.Error(), "no earlier version")
				if second != nil && !done {
					t.Errorf("call %d late %v: %v, then %v", n, late, first, second)
				}
			}
			if w.apps["demo-shop"] != "A" || len(w.repos["demo-shop"].commits) != 1 {
				t.Errorf("call %d late %v: runs %s after %d commits", n, late, w.apps["demo-shop"], len(w.repos["demo-shop"].commits))
			}
		}
	}
}

func TestRollbackRefuses(t *testing.T) {
	w := history(t, "A B")
	if _, _, err := w.manager().Rollback(ctx, "nothing"); err == nil || !strings.Contains(err.Error(), "launchpad status") {
		t.Errorf("unknown: %v", err)
	}
	w.off = true
	if _, _, err := w.manager().Rollback(ctx, "demo-shop"); err == nil || !strings.Contains(err.Error(), "launchpad up") {
		t.Errorf("cluster off: %v", err)
	}
	w.off = false
	m := w.manager()
	m.Confirm = func(string) bool { t.Error("asks, although a rollback is easy to undo"); return true }
	w.failAt = len(w.calls) + 1
	if _, _, err := m.Rollback(ctx, "demo-shop"); err == nil || errors.Is(err, ErrDeclined) {
		t.Errorf("got %v", err)
	}
	if len(w.writes) > 0 {
		t.Errorf("wrote %q", w.writes)
	}
}
