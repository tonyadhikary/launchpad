package cli

import (
	"bytes"
	"context"
	"encoding/base64"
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
	oldToken    = "ghp_expired"
	otherToken  = "ghp_ofSomebodyElse"
	webhook     = "https://discord.com/api/webhooks/1/verySecret"
)

type upResult struct {
	calls  []string
	stdin  string
	output string
	asked  int
	waited bool
	err    error
}

// fakeGitHub answers questions about tokens.
func fakeGitHub(t *testing.T) {
	t.Helper()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scopes, login := "read:packages", "Someone" // GitHub names ignore case
		switch strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ") {
		case strongToken:
			scopes = "read:packages, repo"
		case otherToken:
			login = "stranger"
		case oldToken:
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("X-OAuth-Scopes", scopes)
		_, _ = w.Write([]byte(`{"login":"` + login + `"}`))
	}))
	t.Cleanup(api.Close)

	old := upDeps
	t.Cleanup(func() { upDeps = old })
	upDeps.apiURL = api.URL
}

// runUp runs the command against a pretend cluster. Replies are matched by a
// part of the command line and come before the defaults.
func runUp(t *testing.T, replies map[string]string, typed []string, args ...string) upResult {
	t.Helper()
	var res upResult
	fakeGitHub(t)
	upDeps.waitForWeb = func(context.Context) error { res.waited = true; return nil }
	if replies["offline"] != "" {
		upDeps.apiURL = "http://127.0.0.1:1"
	}
	upDeps.checkWebhook = func(_ context.Context, address string) error {
		if address != webhook {
			return errors.New("this is not a Discord webhook")
		}
		return nil
	}
	upDeps.readSecret = func() (string, error) {
		if res.asked >= len(typed) {
			return "", errNoTerminal
		}
		res.asked++
		return typed[res.asked-1], nil
	}

	defaults := map[string]string{
		"cluster list":           existing,
		"config get-contexts":    "k3d-launchpad\n",
		"gh api user":            `{"login":"someone"}`,
		"contents/services":      "[]",
		"get secret alertmana":   storedWebhook,
		"gh api repos/":          "public\n",
		"launchpad/git/ref/tags": `{"ref":"refs/tags/v"}`,
		"get secret ghcr":        "",
		"helm status":            `{"info":{"status":"deployed"}}`,
		"get application moni":   `{"status":{"sync":{"status":"Synced"},"health":{"status":"Healthy"}}}`,
		"get secret grafana-adm": "secret/grafana-admin",
	}
	f := &run.Fake{Reply: func(c run.Cmd) (string, error) {
		line := c.Name + " " + strings.Join(c.Args, " ")
		for _, set := range []map[string]string{replies, defaults} {
			best := ""
			for part := range set {
				if strings.Contains(line, part) && len(part) > len(best) {
					best = part
				}
			}
			if best == "" {
				continue
			}
			if text, isErr := strings.CutPrefix(set[best], "error: "); isErr {
				return "", errors.New(text)
			}
			return set[best], nil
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

// storedWebhook is the Secret with the alert settings, as 0.2.0 wrote it.
var storedWebhook = `{"data":{"alertmanager.yaml":"` + base64.StdEncoding.EncodeToString([]byte(
	`{"receivers":[{"name":"discord","discord_configs":[{"webhook_url":"`+webhook+`"}]}]}`)) + `"}}`

// stored is the Secret that holds a token.
func stored(token string) string {
	docker := base64.StdEncoding.EncodeToString([]byte(`{"auths":{"ghcr.io":{"password":"` + token + `"}}}`))
	return `{"data":{".dockerconfigjson":"` + docker + `"}}`
}

func TestUpOrder(t *testing.T) {
	res := runUp(t, nil, []string{goodToken})
	if res.err != nil {
		t.Fatal(res.err)
	}
	last := -1
	for _, want := range []string{"docker version", "k3d cluster list", "get secret ghcr", "get secret alertmanager", "helm upgrade --install argocd", "get application monitoring", "helm upgrade --install argo-rollouts", "annotate applicationset"} {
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
	if !res.waited {
		t.Error("printed the addresses before they answer")
	}
	if !strings.Contains(res.stdin, "github.com/someone/launchpad-state.git") {
		t.Error("the service list is not the signed-in person's")
	}
	for _, want := range []string{"http://grafana.localhost:8080", "http://argocd.localhost:8080"} {
		if !strings.Contains(res.output, want) {
			t.Errorf("output lacks %s", want)
		}
	}
}

func TestUpFailureSaysWhatNext(t *testing.T) {
	res := runUp(t, map[string]string{"get secret ghcr": stored(goodToken), "get secret grafana-adm": "error: disk is full"}, nil)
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
	have := map[string]string{"get secret ghcr": stored(goodToken)}
	if res := runUp(t, have, []string{goodToken}); res.err != nil || res.asked != 0 {
		t.Errorf("asked %d times, error %v", res.asked, res.err)
	}
	if res := runUp(t, have, []string{goodToken}, "--new-token"); res.err != nil || res.asked != 1 {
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

func TestUpNeedsPublicRepositories(t *testing.T) {
	for _, repo := range []string{"someone/launchpad", "someone/launchpad-state"} {
		for _, answer := range []string{"private\n", "error: HTTP 404"} {
			res := runUp(t, map[string]string{"gh api repos/" + repo + " ": answer}, []string{goodToken})
			if res.err == nil || !strings.Contains(res.err.Error(), repo+" ") || !strings.Contains(res.err.Error(), "README") {
				t.Errorf("%s %q: got %v", repo, answer, res.err)
			}
			if strings.Contains(strings.Join(res.calls, "\n"), "cluster") {
				t.Errorf("%s: touched the cluster first", repo)
			}
		}
	}
}

// A fork that was updated on GitHub's website has the code, but not the tags.
func TestUpNeedsVersionTag(t *testing.T) {
	res := runUp(t, map[string]string{"someone/launchpad/git/ref/tags/v" + Version: "error: gh: Not Found (HTTP 404)"}, []string{goodToken})
	if res.err == nil || !strings.Contains(res.err.Error(), "v"+Version) || !strings.Contains(res.err.Error(), "git push") {
		t.Errorf("got %v", res.err)
	}
	if strings.Contains(strings.Join(res.calls, "\n"), "cluster") {
		t.Error("touched the cluster first")
	}
}

func TestUpExpiredToken(t *testing.T) {
	res := runUp(t, map[string]string{"get secret ghcr": stored(oldToken)}, []string{goodToken})
	if res.err != nil || res.asked != 1 || !strings.Contains(res.output, "wrong or expired") {
		t.Errorf("asked %d times, error %v, output:\n%s", res.asked, res.err, res.output)
	}
	if !strings.Contains(res.stdin, goodToken) {
		t.Error("did not store the new token")
	}
}

func TestUpTokenOfOtherAccount(t *testing.T) {
	res := runUp(t, nil, []string{otherToken, goodToken})
	if res.err != nil || res.asked != 2 || !strings.Contains(res.output, "stranger") {
		t.Errorf("asked %d times, error %v, output:\n%s", res.asked, res.err, res.output)
	}
	if strings.Contains(res.stdin, otherToken) {
		t.Error("stored a token of another account")
	}
}

func TestUpOfflineKeepsStoredToken(t *testing.T) {
	res := runUp(t, map[string]string{"get secret ghcr": stored(goodToken), "offline": "yes"}, nil)
	if res.err != nil || res.asked != 0 || !strings.Contains(res.output, "could not check") {
		t.Errorf("asked %d times, error %v, output:\n%s", res.asked, res.err, res.output)
	}
}

func TestUpSignIn(t *testing.T) {
	for answer, want := range map[string]string{
		"error: gh: Bad credentials (HTTP 401)":      "gh auth login",
		"error: dial tcp: lookup api.github.com: no": "internet connection",
	} {
		res := runUp(t, map[string]string{"gh api user": answer}, nil)
		if res.err == nil || !strings.Contains(res.err.Error(), want) {
			t.Errorf("%s: got %v", answer, res.err)
		}
		if strings.Contains(want, "internet") && strings.Contains(res.err.Error(), "auth login") {
			t.Error("tells people to sign in again while they are offline")
		}
	}
}

func TestUpAsksForWebhookOnce(t *testing.T) {
	have := map[string]string{"get secret ghcr": stored(goodToken)}
	// The settings are written anew, because each version of Launchpad may change them.
	res := runUp(t, have, []string{webhook})
	if res.err != nil || res.asked != 0 || !strings.Contains(res.stdin, webhook) || !strings.Contains(res.stdin, "ReleaseUndone") {
		t.Errorf("asked again: %d, %v", res.asked, res.err)
	}
	if strings.Contains(res.output+strings.Join(res.calls, "\n"), "verySecret") {
		t.Error("the stored webhook is in the output or in the arguments")
	}
	if res := runUp(t, have, []string{webhook}, "--new-webhook"); res.err != nil || !strings.Contains(res.stdin, webhook) {
		t.Errorf("--new-webhook: %v", res.err)
	}
	have["get secret alertmana"] = ""
	res = runUp(t, have, []string{"wrong", webhook})
	if res.err != nil || res.asked != 2 || !strings.Contains(res.stdin, webhook) {
		t.Errorf("asked %d times, %v", res.asked, res.err)
	}
	if strings.Contains(res.output+strings.Join(res.calls, "\n"), "verySecret") {
		t.Error("the webhook is in the output or in the arguments")
	}
}

func TestUpWithoutDiscord(t *testing.T) {
	have := map[string]string{"get secret ghcr": stored(goodToken), "get secret alertmana": ""}
	// Enter means no. Without a terminal nobody can answer, and alerts are optional.
	for _, typed := range [][]string{{""}, nil} {
		res := runUp(t, have, typed)
		if res.err != nil || !strings.Contains(res.stdin, "alertmanager.yaml") || !strings.Contains(res.output, "--new-webhook") {
			t.Errorf("%v: %v\n%s", typed, res.err, res.output)
		}
	}
}
