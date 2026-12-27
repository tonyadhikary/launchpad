package service

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/tonyadhikary/launchpad/internal/github"
)

// deletable is a world with a finished service, as launchpad new leaves it.
func deletable(t *testing.T) *world {
	w := newWorld(t)
	if err := w.manager().New(ctx, shop); err != nil {
		t.Fatal(err)
	}
	w.calls, w.writes = nil, nil
	return w
}

func (w *world) deleted(t *testing.T) {
	t.Helper()
	if _, there := w.repos["launchpad-state"].files["services/"+shop+".yaml"]; there {
		t.Error("still in the list")
	}
	if _, runs := w.apps[shop]; runs || w.apps["demo-shop"] != "d1" {
		t.Errorf("running: %v", w.apps)
	}
	if r := w.repos[shop]; r == nil || !r.archived || len(r.files) == 0 {
		t.Error("the code must stay, in an archived repository")
	}
}

func TestDelete(t *testing.T) {
	w := deletable(t)
	w.before = func(line string) {
		if _, runs := w.apps[shop]; runs && strings.Contains(line, "PATCH") {
			t.Error("archives before the service is gone")
		}
	}
	var asked string
	m := w.manager()
	m.Confirm = func(q string) bool { asked = q; return true }
	if err := m.Delete(ctx, shop); err != nil {
		t.Fatal(err)
	}
	w.deleted(t)
	if want := "This stops payments-api and archives someone/payments-api. The code stays, and the name stays taken. Continue?"; asked != want {
		t.Errorf("asked %q", asked)
	}
	want := []string{"DELETE repos/someone/launchpad-state/contents/services/payments-api.yaml", "PATCH repos/someone/payments-api"}
	if !slices.Equal(w.writes, want) {
		t.Errorf("wrote %q", w.writes)
	}
}

func TestDeleteRecoversFromEveryFailure(t *testing.T) {
	probe := deletable(t)
	if err := probe.manager().Delete(ctx, shop); err != nil {
		t.Fatal(err)
	}
	if len(probe.calls) < 6 {
		t.Fatalf("only %d calls, so this test proves little", len(probe.calls))
	}
	for n := 1; n <= len(probe.calls); n++ {
		for _, late := range []bool{false, true} {
			t.Run(fmt.Sprintf("call %d late %v", n, late), func(t *testing.T) {
				w := deletable(t)
				w.failAt, w.tooLate = n, late
				_ = w.manager().Delete(ctx, shop)
				w.failAt = 0
				if err := w.manager().Delete(ctx, shop); err != nil {
					t.Fatal(err)
				}
				w.deleted(t)
			})
		}
	}
}

func TestDeleteHalfFinishedNew(t *testing.T) {
	w := newWorld(t)
	w.repos[shop] = &fakeRepo{description: github.Marker, files: map[string]string{"README.md": "x"}}
	if err := w.manager().Delete(ctx, shop); err != nil {
		t.Fatal(err)
	}
	w.deleted(t)
}

func TestDeleteRefuses(t *testing.T) {
	w := newWorld(t)
	w.repos["bank"] = &fakeRepo{description: "My bank project"}
	w.repos["launchpad-state"].files["services/stolen.yaml"] = entry("stranger", "stolen")
	m := w.manager()
	m.Confirm = func(string) bool { t.Error("asks"); return true }
	for name, want := range map[string]string{"bank": "launchpad status", "nothing": "launchpad status", "stolen": "stranger", "launchpad": "", "launchpad-state": "", "a/../bank": ""} {
		if err := m.Delete(ctx, name); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(w.writes) > 0 {
		t.Errorf("wrote %q", w.writes)
	}
}

func TestDeleteClusterOff(t *testing.T) {
	w := deletable(t)
	w.off = true
	var said []string
	m := w.manager()
	m.Say = func(s string) { said = append(said, s) }
	if err := m.Delete(ctx, shop); err != nil {
		t.Fatal(err)
	}
	if !w.repos[shop].archived || !strings.Contains(strings.Join(said, "\n"), "launchpad up") {
		t.Errorf("said %q", said)
	}
}

func TestDeleteAsks(t *testing.T) {
	w := deletable(t)
	m := w.manager()
	m.Confirm = func(string) bool { return false }
	if err := m.Delete(ctx, shop); !errors.Is(err, ErrDeclined) || len(w.writes) > 0 {
		t.Errorf("%v, wrote %q", err, w.writes)
	}
}
