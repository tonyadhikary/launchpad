package service

import (
	"context"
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

// C stopped working, and the first rollback to B was cut off. Nothing runs.
func TestRollbackAgainWhileNothingRuns(t *testing.T) {
	w := history(t, "A B C")
	w.repos["demo-shop"].setTag("B")
	w.broken["B"], w.apps["demo-shop"] = "Starting", ""
	if _, to, _ := w.manager().Rollback(ctx, "demo-shop"); to != "B" || len(w.writes) > 0 {
		t.Errorf("went to %s, wrote %q", to, w.writes)
	}
}

// The release arrives after the file was read, but before the history was.
func TestRollbackDuringReleaseBetweenReads(t *testing.T) {
	w := history(t, "A B")
	w.before = func(line string) {
		if strings.Contains(line, "graphql") {
			w.before = nil
			w.repos["demo-shop"].setTag("C")
		}
	}
	_, _, err := w.manager().Rollback(ctx, "demo-shop")
	if err == nil || !strings.Contains(err.Error(), "a new release arrived, nothing was changed") || len(w.writes) > 0 {
		t.Errorf("got %v, wrote %q", err, w.writes)
	}
}

func TestRollbackReplacedWhileWaiting(t *testing.T) {
	w := history(t, "A B")
	w.broken["A"] = "Starting"
	w.before = func(line string) {
		if len(w.writes) > 0 && strings.Contains(line, "get pods") {
			w.before = nil
			w.repos["demo-shop"].setTag("C")
		}
	}
	_, _, err := w.manager().Rollback(ctx, "demo-shop")
	if err == nil || !strings.Contains(err.Error(), "newer release C") || strings.Contains(err.Error(), "launchpad rollback") {
		t.Errorf("got %v", err)
	}
}

// Going back further would not help against an expired token.
func TestRollbackExpiredToken(t *testing.T) {
	w := history(t, "A B")
	w.broken["A"] = "ImagePullBackOff"
	m := w.manager()
	m.CheckToken = func(context.Context) error { return github.ErrBadToken }
	_, _, err := m.Rollback(ctx, "demo-shop")
	if err == nil || !strings.Contains(err.Error(), "launchpad up --new-token") || strings.Contains(err.Error(), "launchpad rollback") {
		t.Errorf("got %v", err)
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

// passed are the checks of a version that went through every step.
func passed(v string) []string {
	return []string{checks(v, "", "Successful", "Run Terminated"), checks(v, "1", "Successful", ""), checks(v, "3", "Successful", "")}
}

func TestRollbackSkips(t *testing.T) {
	rejected := []string{checks("B", "", "Successful", "Run Terminated"), checks("B", "1", "Failed", "")}
	for name, tc := range map[string]struct {
		runs []string
		want string
	}{
		"rejected":                       {rejected, "A"},
		"rejected at 50%":                {[]string{checks("B", "1", "Successful", ""), checks("B", "3", "Failed", "")}, "A"},
		"never started":                  {[]string{checks("B", "", "Failed", "")}, "A"},
		"replaced halfway":               {[]string{checks("B", "1", "Successful", ""), checks("B", "3", "Successful", "Run Terminated")}, "A"},
		"passed":                         {passed("B"), "B"},
		"passed, then its settings fail": {append(passed("B"), rejected...), "B"},
		"unknown":                        {nil, "B"},
	} {
		w := history(t, "A B C")
		w.runs = append(tc.runs, passed("C")...)
		if _, to, err := w.manager().Rollback(ctx, "demo-shop"); err != nil || to != tc.want {
			t.Errorf("%s: went to %s, %v", name, to, err)
		}
	}
}

func TestRollbackNothingLeft(t *testing.T) {
	w := history(t, "A B C")
	w.runs = []string{checks("A", "1", "Failed", ""), checks("B", "1", "Failed", "")}
	_, _, err := w.manager().Rollback(ctx, "demo-shop")
	if err == nil || !strings.Contains(err.Error(), "rejected") || len(w.writes) > 0 {
		t.Errorf("got %v, wrote %q", err, w.writes)
	}
}

// B was rejected or has a part of the traffic, and A still runs.
func TestRollbackFromRelease(t *testing.T) {
	for name, r := range map[string]fakeRelease{
		"rejected":  {stable: "A", newest: "B", abort: true},
		"releasing": {stable: "A", newest: "B", share: 10},
	} {
		w := history(t, "A B")
		w.custom, w.pod = &r, []string{copyOf("A", readyCopy), copyOf("B", readyCopy)}
		looks := 0
		w.before = func(line string) {
			if len(w.writes) == 0 || !strings.Contains(line, "get rollouts") {
				return
			}
			if looks++; looks == 3 { // Argo CD needed a moment
				w.custom = &fakeRelease{stable: "A", newest: "A"}
			}
		}
		if _, to, err := w.manager().Rollback(ctx, "demo-shop"); err != nil || to != "A" || looks != 3 {
			t.Errorf("%s: went to %s after %d looks, %v", name, to, looks, err)
		}
	}
}

// The old version may be too old to return to at once, so it is checked again.
func TestRollbackIsRejected(t *testing.T) {
	w := history(t, "A B C")
	w.before = func(line string) {
		if len(w.writes) > 0 {
			w.custom = &fakeRelease{stable: "C", newest: "B", abort: true, message: "stopped"}
			w.pod = []string{copyOf("C", readyCopy)}
		}
	}
	_, _, err := w.manager().Rollback(ctx, "demo-shop")
	if err == nil || !strings.Contains(err.Error(), "rejected: stopped") || !strings.Contains(err.Error(), "launchpad rollback demo-shop") || !strings.Contains(err.Error(), "C keeps running") {
		t.Errorf("got %v", err)
	}
	if _, to, _ := w.manager().Rollback(ctx, "demo-shop"); to != "A" {
		t.Errorf("then went to %s", to)
	}
}
