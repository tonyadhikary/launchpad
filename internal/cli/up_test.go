package cli

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tonyadhikary/launchpad/internal/run"
)

const (
	goodToken   = "ghp_notARealToken"
	strongToken = "ghp_canDoTooMuch"
)

type upResult struct {
	calls  []string
	stdin  string
	output string
	asked  int
	err    error
}

// runUp runs the command against a pretend cluster. Replies are matched by a
// part of the command line and come before the defaults.
func runUp(t *testing.T, replies map[string]string, typed []string, args ...string) upResult {
	t.Helper()
	var res upResult
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scopes := "read:packages"
		if strings.HasSuffix(r.Header.Get("Authorization"), strongToken) {
			scopes = "read:packages, repo"
		}
		w.Header().Set("X-OAuth-Scopes", scopes)
		_, _ = w.Write([]byte(`{"login":"someone"}`))
	}))
	t.Cleanup(api.Close)

	old := upDeps
	t.Cleanup(func() { upDeps = old })
	upDeps.apiURL = api.URL
	upDeps.waitForWeb = func(context.Context) error { return nil }
	upDeps.readSecret = func() (string, error) {
		if res.asked >= len(typed) {
			return "", errNoTerminal
		}
		res.asked++
		return typed[res.asked-1], nil
	}

	defaults := map[string]string{
		"cluster list":           existing,
		"gh api user":            "someone\n",
		"get secret ghcr":        "",
		"helm status":            `{"info":{"status":"deployed"}}`,
		"get application moni":   `{"status":{"sync":{"status":"Synced"},"health":{"status":"Healthy"}}}`,
		"get secret grafana-adm": "secret/grafana-admin",
	}
	f := &run.Fake{Reply: func(c run.Cmd) (string, error) {
		line := c.Name + " " + strings.Join(c.Args, " ")
		for _, set := range []map[string]string{replies, defaults} {
			for part, out := range set {
				if strings.Contains(line, part) {
					if text, isErr := strings.CutPrefix(out, "error: "); isErr {
						return "", errors.New(text)
					}
					return out, nil
				}
			}
		}
		return "", nil
	}}
	var out bytes.Buffer
	root := NewRoot(f, strings.NewReader(""), &out)
	root.SetArgs(append([]string{"up"}, args...))
	res.err = root.Execute()
	res.output = out.String()
	for _, c := range f.Calls {
		res.calls = append(res.calls, c.Name+" "+strings.Join(c.Args, " "))
		res.stdin += c.Stdin + "\n"
	}
	return res
}

const tokenStored = "secret/ghcr\n"

func TestUpOrder(t *testing.T) {
	res := runUp(t, nil, []string{goodToken})
	if res.err != nil {
		t.Fatal(res.err)
	}
	last := -1
	for _, want := range []string{"docker version", "k3d cluster list", "get secret ghcr", "helm upgrade --install argocd", "get application monitoring", "wait applicationset"} {
		at := -1
		for i, c := range res.calls {
			if strings.Contains(c, want) {
				at = i
				break
			}
		}
		if at <= last {
			t.Errorf("%q was call %d, after call %d", want, at, last)
		}
		last = at
	}
	for _, want := range []string{"http://grafana.localhost:8080", "http://argocd.localhost:8080"} {
		if !strings.Contains(res.output, want) {
			t.Errorf("output lacks %s", want)
		}
	}
}

func TestUpFailureSaysWhatNext(t *testing.T) {
	res := runUp(t, map[string]string{"get secret ghcr": tokenStored, "get secret grafana-adm": "error: disk is full"}, nil)
	if res.err == nil {
		t.Fatal("expected an error")
	}
	for _, want := range []string{"monitoring", "disk is full", "Run launchpad up again to continue"} {
		if !strings.Contains(res.err.Error(), want) {
			t.Errorf("error lacks %q: %v", want, res.err)
		}
	}
	if strings.Contains(res.stdin, "ApplicationSet") {
		t.Error("carried on after a failure")
	}
}

func TestUpAsksForTokenOnce(t *testing.T) {
	stored := map[string]string{"get secret ghcr": tokenStored}
	if res := runUp(t, stored, []string{goodToken}); res.err != nil || res.asked != 0 {
		t.Errorf("asked %d times, error %v", res.asked, res.err)
	}
	if res := runUp(t, stored, []string{goodToken}, "--new-token"); res.err != nil || res.asked != 1 {
		t.Errorf("--new-token asked %d times, error %v", res.asked, res.err)
	}
}

func TestUpAsksAgainAfterBadToken(t *testing.T) {
	res := runUp(t, nil, []string{"", strongToken, goodToken})
	if res.err != nil || res.asked != 3 {
		t.Errorf("asked %d times, error %v", res.asked, res.err)
	}
	if !strings.Contains(res.output, "can do more than read packages") {
		t.Error("does not say why the token was refused")
	}
	if strings.Contains(res.stdin, strongToken) {
		t.Error("stored a refused token")
	}
}

func TestUpGivesUpAfterThreeBadTokens(t *testing.T) {
	res := runUp(t, nil, []string{strongToken, strongToken, strongToken, goodToken})
	if res.err == nil || res.asked != 3 {
		t.Errorf("asked %d times, error %v", res.asked, res.err)
	}
}

func TestUpNeedsTerminalForToken(t *testing.T) {
	res := runUp(t, nil, nil)
	if res.err == nil || !strings.Contains(res.err.Error(), "terminal") {
		t.Errorf("got %v", res.err)
	}
}

func TestUpNeverPrintsToken(t *testing.T) {
	res := runUp(t, nil, []string{strongToken, goodToken})
	if !strings.Contains(res.stdin, goodToken) {
		t.Fatal("the token was never stored, so this test proves nothing")
	}
	everything := res.output + strings.Join(res.calls, "\n")
	for _, token := range []string{goodToken, strongToken} {
		if strings.Contains(everything, token) {
			t.Error("a token is in the output or in the arguments")
		}
	}
}
