package cli

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/tonyadhikary/launchpad/internal/run"
)

// runService runs a command for services against a working cluster in which
// nothing but the given answers exists. The rest of GitHub is empty.
func runService(t *testing.T, replies map[string]string, typed string, args ...string) (output string, calls []string, err error) {
	t.Helper()
	fakeGitHub(t)
	f := &run.Fake{Reply: func(c run.Cmd) (string, error) {
		line := c.Name + " " + strings.Join(c.Args, " ")
		best := ""
		for part := range replies {
			if strings.Contains(line, part) && len(part) > len(best) {
				best = part
			}
		}
		switch {
		case best != "":
			if text, isErr := strings.CutPrefix(replies[best], "error: "); isErr {
				return "", errors.New(text)
			}
			return replies[best], nil
		case strings.Contains(line, "gh api user") && !strings.Contains(line, "user/repos"):
			return `{"login":"someone"}`, nil
		case strings.Contains(line, "get secret ghcr"):
			return stored(goodToken), nil
		case c.Name == "gh":
			return "", errors.New("gh: Not Found (HTTP 404)")
		}
		return "", nil
	}}
	var out bytes.Buffer
	root := NewRoot(f, strings.NewReader(typed), &out)
	root.SetArgs(args)
	err = root.ExecuteContext(context.Background())
	for _, c := range f.Calls {
		calls = append(calls, c.Name+" "+strings.Join(c.Args, " "))
	}
	return out.String(), calls, err
}

func creates(calls []string) bool {
	return strings.Contains(strings.Join(calls, "\n"), "user/repos")
}

func TestNewAsks(t *testing.T) {
	for _, typed := range []string{"n\n", "\n", ""} {
		out, calls, err := runService(t, nil, typed, "new", "payments-api")
		if err != nil || creates(calls) {
			t.Errorf("%q: %v, created: %v", typed, err, creates(calls))
		}
		if !strings.Contains(out, "PUBLIC repository someone/payments-api. Continue? [y/N]") || !strings.Contains(out, "Nothing was changed") {
			t.Errorf("%q: printed %s", typed, out)
		}
	}
	for _, args := range [][]string{{"new", "payments-api"}, {"new", "payments-api", "--yes"}} {
		out, calls, err := runService(t, nil, "y\n", args...)
		if err == nil || !creates(calls) {
			t.Errorf("%v: %v, created: %v", args, err, creates(calls))
		}
		if len(args) == 3 && strings.Contains(out, "[y/N]") {
			t.Error("--yes asks")
		}
	}
}

func TestNewNeedsWorkingToken(t *testing.T) {
	for name, tc := range map[string]struct{ reply, want string }{
		"none":    {"", "launchpad up"},
		"expired": {stored(oldToken), "launchpad up --new-token"},
		"other":   {stored(otherToken), "launchpad up --new-token"},
	} {
		_, calls, err := runService(t, map[string]string{"get secret ghcr": tc.reply}, "y\n", "new", "payments-api")
		if err == nil || !strings.Contains(err.Error(), tc.want) || creates(calls) {
			t.Errorf("%s: %v, created: %v", name, err, creates(calls))
		}
	}
}

func TestNewNeedsCluster(t *testing.T) {
	_, calls, err := runService(t, map[string]string{"/readyz": "error: connection refused"}, "y\n", "new", "payments-api")
	if err == nil || !strings.Contains(err.Error(), "launchpad up") || creates(calls) {
		t.Errorf("got %v", err)
	}
}

func TestNewArguments(t *testing.T) {
	for _, args := range [][]string{{"new"}, {"new", "a", "b"}, {"new", "Payments"}, {"new", "payments-api", "--template", "rust"}} {
		if _, calls, err := runService(t, nil, "y\n", args...); err == nil || creates(calls) {
			t.Errorf("%v: %v", args, err)
		}
	}
}
