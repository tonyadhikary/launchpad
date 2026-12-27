package cli

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/tonyadhikary/launchpad/internal/run"
)

func runDown(t *testing.T, clusters, answer string, args ...string) (output string, deleted bool) {
	t.Helper()
	f := &run.Fake{Reply: func(c run.Cmd) (string, error) {
		if strings.Join(c.Args, " ") == "cluster list -o json" {
			return clusters, nil
		}
		return "", nil
	}}
	var out bytes.Buffer
	root := NewRoot(f, strings.NewReader(answer), &out)
	root.SetArgs(append([]string{"down"}, args...))
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	for _, c := range f.Calls {
		if strings.Join(c.Args, " ") == "cluster delete launchpad" {
			deleted = true
		}
	}
	return out.String(), deleted
}

const existing = `[{"name":"launchpad","nodes":[{"role":"loadbalancer","State":{"Running":true}},{"role":"server","State":{"Running":true}}]}]`

func TestDownAsksFirst(t *testing.T) {
	cases := []struct {
		name, answer string
		args         []string
		want         bool
	}{
		{"no", "n\n", nil, false},
		{"just enter", "\n", nil, false},
		{"no answer available", "", nil, false},
		{"yes", "y\n", nil, true},
		{"--yes flag", "", []string{"--yes"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, deleted := runDown(t, existing, tc.answer, tc.args...); deleted != tc.want {
				t.Errorf("deleted = %v, want %v", deleted, tc.want)
			}
		})
	}
}

func TestDownNoCluster(t *testing.T) {
	out, deleted := runDown(t, `[]`, "")
	if deleted || !strings.Contains(out, "Nothing to delete") {
		t.Errorf("deleted = %v, output %q", deleted, out)
	}
}

func TestDownExplainsDockerProblems(t *testing.T) {
	for want, dockerErr := range map[string]error{
		"Open Docker Desktop":          errors.New("cannot connect"),
		"its engine is not responding": run.ErrTimeout,
	} {
		f := &run.Fake{Reply: func(c run.Cmd) (string, error) {
			if c.Name == "docker" || c.Name == "k3d" {
				return "", dockerErr
			}
			return "", nil
		}}
		root := NewRoot(f, strings.NewReader(""), &bytes.Buffer{})
		root.SetArgs([]string{"down"})
		if err := root.Execute(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q, got %v", want, err)
		}
	}
}

func TestUnknownCommandFails(t *testing.T) {
	root := NewRoot(&run.Fake{}, strings.NewReader(""), &bytes.Buffer{})
	root.SetArgs([]string{"nonsense"})
	if err := root.Execute(); err == nil {
		t.Error("expected an error")
	}
}
