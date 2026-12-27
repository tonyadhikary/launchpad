package service

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// fakeRelease is what Argo Rollouts knows about demo-shop.
type fakeRelease struct {
	stable, newest string // versions. "d1+" is d1 with other settings
	share          int
	abort, stale   bool
	message        string
	runs           []string
	returned       map[string]bool
}

func version(v string) string { return strings.TrimSuffix(v, "+") }

// created makes A older than B, and settings newer than what they change.
func created(v string) string {
	if v == "" {
		return "2026-12-27T10:00:00Z"
	}
	minute := int(v[0]) % 32
	if strings.HasSuffix(v, "+") {
		minute += 30
	}
	return fmt.Sprintf("2026-12-27T10:%02d:00Z", minute)
}

// checks is a run of checks for a version. Step 1 follows 10%, step 3 follows
// 50%, and "" runs beside the steps.
func checks(v, step, phase, message string, results ...string) string {
	return fmt.Sprintf(`{"kind":"AnalysisRun","metadata":{"labels":{"app.kubernetes.io/name":"demo-shop","rollouts-pod-template-hash":"h-%s","step-index":"%s"},"annotations":{"rollout.argoproj.io/revision":"2"}},"status":{"phase":%q,"message":%q,"metricResults":[%s]}}`,
		v, step, phase, message, strings.Join(results, ","))
}

func result(name, phase, value string) string {
	return fmt.Sprintf(`{"name":%q,"phase":%q,"measurements":[{"phase":"Error"},{"phase":%q,"value":%q}]}`, name, phase, phase, value)
}

func (r fakeRelease) items(service string) []string {
	generation := 7
	if r.stale {
		generation = 8
	}
	image := func(v string) string {
		return `"template":{"spec":{"containers":[{"image":"localhost:5000/someone/` + service + ":" + version(v) + `"}]}}`
	}
	items := []string{fmt.Sprintf(`{"kind":"Rollout","metadata":{"name":%q,"generation":%d,"annotations":{"launchpad-max-failures":"0.05","launchpad-max-seconds":"0.5","rollout.argoproj.io/revision":"2"}},
		"spec":{%s},"status":{"observedGeneration":"7","abort":%v,"message":%q,"currentPodHash":"h-%s","stableRS":"h-%s","canary":{"weights":{"canary":{"weight":%d}}}}}`,
		service, generation, image(r.newest), r.abort, r.message, r.newest, r.stable, r.share)}
	seen := map[string]bool{}
	for _, v := range append([]string{r.stable, r.newest}, "A", "B", "B+", "C") {
		if !seen[v] {
			items = append(items, fmt.Sprintf(`{"kind":"ReplicaSet","metadata":{"labels":{"app.kubernetes.io/name":%q,"rollouts-pod-template-hash":"h-%s"},"annotations":{"launchpad-returned-to":"%v"},"creationTimestamp":%q},"spec":{%s},"status":{"observedGeneration":3}}`,
				service, v, r.returned[v], created(v), image(v)))
		}
		seen[v] = true
	}
	return append(items, r.runs...)
}

// copyOf is a pod of demo-shop.
func copyOf(v, status string) string {
	return fmt.Sprintf(`{"metadata":{"labels":{"app.kubernetes.io/name":"demo-shop","rollouts-pod-template-hash":"h-%s"}},"spec":{"containers":[{"image":"ghcr.io/someone/demo-shop:%s"}]},"status":{"phase":"Running","containerStatuses":[%s]}}`, v, version(v), status)
}

const (
	readyCopy = `{"ready":true,"state":{"running":{}}}`
	crashing  = `{"ready":false,"state":{"waiting":{"reason":"CrashLoopBackOff"}}}`
)

// during is a world in the middle or at the end of a release from d1.
func during(t *testing.T, r fakeRelease, newCopy string) *world {
	w := newWorld(t)
	w.repos["demo-shop"].setTag(version(r.newest))
	w.custom = &r
	w.pod = []string{copyOf(r.stable, readyCopy)}
	if newCopy != "" {
		w.pod = append(w.pod, copyOf(r.newest, newCopy))
	}
	return w
}

func statusOf(t *testing.T, w *world) Status {
	t.Helper()
	got, err := w.manager().Status(ctx, "demo-shop")
	if err != nil || len(got) != 1 {
		t.Fatalf("%+v, %v", got, err)
	}
	return got[0]
}

func TestStatusRejected(t *testing.T) {
	for name, tc := range map[string]struct{ run, message, copy, want string }{
		"failures": {run: checks("d2", "1", "Failed", "", result("slowness", "Successful", "[0.2]"), result("failures", "Failed", "[0.4081632653061224]")),
			want: "41% of requests failed while it had 10% of the traffic. The limit is 5%"},
		"slowness": {run: checks("d2", "3", "Failed", "", result("slowness", "Failed", "[0.812]"), result("failures", "Successful", "[0]")),
			want: "more than 5% of requests took longer than 0.5 seconds while it had 50% of the traffic"},
		"one page": {run: checks("d2", "3", "Failed", "", result("page", "Failed", "[1]"), result("failures", "Successful", "[0.04]")),
			want: "100% of the requests to one page failed while it had 50% of the traffic. The limit is 5%"},
		"every page": {run: checks("d2", "1", "Failed", "", result("failures", "Failed", "[0.4]"), result("page", "Failed", "[0.6]")),
			want: "40% of requests failed while it had 10% of the traffic. The limit is 5%"},
		"hangs": {run: checks("d2", "", "Failed", "", result("answering", "Failed", "[0]")), want: "it reported no finished request for a minute"},
		"failures, then a crash": {run: checks("d2", "1", "Failed", "", result("failures", "Failed", "[0.4]")), copy: crashing,
			want: "40% of requests failed while it had 10% of the traffic. The limit is 5%"},
		"running":           {run: checks("d2", "", "Failed", "", result("traffic", "Failed", ""), result("running", "Failed", "[0]")), want: "it did not start, or it stopped"},
		"running, and seen": {run: checks("d2", "", "Failed", "", result("running", "Failed", "[0]")), copy: crashing, want: "it keeps crashing after it starts"},
		"unusable checks":   {run: checks("d2", "", "Error", "metric is invalid"), want: "its checks could not run: metric is invalid"},
		"by hand":           {run: checks("d2", "1", "Successful", "Run Terminated"), message: "stopped by hand", want: "stopped by hand"},
	} {
		w := during(t, fakeRelease{stable: "d1", newest: "d2", abort: true, message: tc.message, runs: []string{tc.run}}, tc.copy)
		s := statusOf(t, w)
		if s.Running != "d1" || !s.Healthy || s.Problem != "" || s.Rejected != "d2" || s.Reason != tc.want {
			t.Errorf("%s: %+v", name, s)
		}
	}
}

// The checks of an earlier attempt say nothing about this one.
func TestStatusRejectedBefore(t *testing.T) {
	old := strings.Replace(checks("d2", "1", "Failed", "", result("failures", "Failed", "[0.4]")), `revision":"2"`, `revision":"1"`, 1)
	s := statusOf(t, during(t, fakeRelease{stable: "d1", newest: "d2", abort: true, runs: []string{old, checks("d2", "", "Failed", "", result("running", "Failed", "[0]"))}}, ""))
	if s.Reason != "it did not start, or it stopped" {
		t.Errorf("got %+v", s)
	}
}

func TestStatusRejectedAndOldOneStopped(t *testing.T) {
	w := during(t, fakeRelease{stable: "d1", newest: "d2", abort: true, message: "stopped"}, "")
	w.pod = []string{copyOf("d1", crashing)}
	if s := statusOf(t, w); s.Healthy || s.Running != "" || s.Rejected != "d2" || !strings.Contains(s.Problem, "crashing") {
		t.Errorf("got %+v", s)
	}
}

func TestStatusReleasing(t *testing.T) {
	missing := func(n int) string {
		return checks("d2", "1", "Running", "", fmt.Sprintf(`{"name":"failures","phase":"Running","consecutiveError":%d}`, n))
	}
	for _, tc := range []struct {
		share int
		run   string
		copy  string
		want  string
	}{
		{0, checks("d2", "", "Running", ""), `{"state":{"waiting":{"reason":"ContainerCreating"}}}`, "it is still starting"},
		{0, checks("d2", "", "Running", ""), "", "it is still starting"},
		{0, checks("d2", "", "Running", ""), crashing, "it keeps crashing after it starts"},
		{10, checks("d2", "1", "Running", ""), readyCopy, "10% of the traffic"},
		{10, missing(1), readyCopy, "10% of the traffic"},
		{10, missing(2), readyCopy, "waiting at 10%, because there are no measurements yet"},
		{50, checks("d2", "3", "Running", ""), readyCopy, "50% of the traffic"},
		{50, checks("d2", "3", "Running", ""), crashing, "it keeps crashing after it starts"},
	} {
		s := statusOf(t, during(t, fakeRelease{stable: "d1", newest: "d2", share: tc.share, runs: []string{tc.run}}, tc.copy))
		if s.Running != "d1" || s.Healthy || !s.Releasing || s.Rejected != "" || s.Problem != tc.want {
			t.Errorf("%d%%: %+v, want %s", tc.share, s, tc.want)
		}
	}
}

// Argo Rollouts has not looked at the newest settings yet, so what it says is
// about the release before.
func TestStatusJustReleased(t *testing.T) {
	s := statusOf(t, during(t, fakeRelease{stable: "d1", newest: "d2", abort: true, stale: true}, ""))
	if s.Rejected != "" || !s.Releasing || s.Healthy {
		t.Errorf("got %+v", s)
	}
	s = statusOf(t, during(t, fakeRelease{stable: "d2", newest: "d2", stale: true}, readyCopy))
	if s.Healthy {
		t.Errorf("got %+v", s)
	}
}

func TestStatusSettings(t *testing.T) {
	s := statusOf(t, during(t, fakeRelease{stable: "d1", newest: "d1+", abort: true, message: "stopped"}, crashing))
	if s.Running != "d1" || s.Rejected != "d1" || !s.Settings || !s.Healthy || !strings.Contains(s.Reason, "crashing") {
		t.Errorf("rejected: %+v", s)
	}
	s = statusOf(t, during(t, fakeRelease{stable: "d1", newest: "d1+", share: 10}, readyCopy))
	if s.Running != "d1" || !s.Releasing || !s.Settings || s.Problem != "10% of the traffic" {
		t.Errorf("releasing: %+v", s)
	}
}

func TestStatusOldCopiesAfterRelease(t *testing.T) {
	w := during(t, fakeRelease{stable: "d2", newest: "d2"}, readyCopy)
	w.pod = append(w.pod, copyOf("d1", readyCopy))
	if s := statusOf(t, w); !s.Healthy || s.Running != "d2" || s.Problem != "" {
		t.Errorf("got %+v", s)
	}
}

func TestStatusNotAppliedYet(t *testing.T) {
	w := during(t, fakeRelease{stable: "d1", newest: "d1"}, "")
	w.repos["demo-shop"].setTag("d2")
	if s := statusOf(t, w); s.Healthy || s.Running != "d1" || !strings.Contains(s.Problem, "Argo CD has not started it yet") {
		t.Errorf("got %+v", s)
	}
}

func TestStatusBeforeUp(t *testing.T) {
	w := newWorld(t)
	w.rolloutsErr = errors.New(`error: the server doesn't have a resource type "rollouts"`)
	said := ""
	m := w.manager()
	m.Say = func(line string) { said += line }
	if got, err := m.Status(ctx, ""); err != nil || !got[0].Healthy || !strings.Contains(said, "launchpad up") {
		t.Errorf("%+v, %v, said %q", got, err, said)
	}
	w.rolloutsErr = errors.New("connection refused")
	if _, err := w.manager().Status(ctx, ""); err == nil {
		t.Error("expected an error")
	}
}
