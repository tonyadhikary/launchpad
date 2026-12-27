package github

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/tonyadhikary/launchpad/internal/run"
)

var ctx = context.Background()

func line(c run.Cmd) string { return strings.Join(append([]string{c.Name}, c.Args...), " ") }

// answers replies by a part of the command line or of what was sent. The first
// match wins, and an answer that starts with "error: " is a failure.
func answers(pairs ...string) (Client, *run.Fake) {
	f := &run.Fake{}
	f.Reply = func(c run.Cmd) (string, error) {
		for i := 0; i < len(pairs); i += 2 {
			if strings.Contains(line(c)+"\n"+c.Stdin, pairs[i]) {
				if text, bad := strings.CutPrefix(pairs[i+1], "error: "); bad {
					return "", errors.New(text)
				}
				return pairs[i+1], nil
			}
		}
		return "{}", nil
	}
	return Client{Run: f, Owner: "someone"}, f
}

func TestErrorsAreNamed(t *testing.T) {
	named := []error{ErrNotFound, ErrSignedOut, ErrConflict, ErrUnreachable}
	for _, tc := range []struct {
		text string
		want error
	}{
		{"gh: Not Found (HTTP 404)", ErrNotFound},
		{"gh: Bad credentials (HTTP 401)", ErrSignedOut},
		{"To get started with GitHub CLI, please run:  gh auth login", ErrSignedOut},
		{"gh: does not match (HTTP 409)", ErrConflict},
		{`Get "https://api.github.com/user": dial tcp: no such host`, ErrUnreachable},
		{"gh: Server Error (HTTP 500)", ErrUnreachable},
		{"read tcp 1.2.3.4: wsarecv: closed", ErrUnreachable},
		{"unexpected EOF", ErrUnreachable},
		{"gh: Forbidden (HTTP 403)", nil},
	} {
		c, _ := answers("gh api", "error: "+tc.text)
		_, err := c.ReadFile(ctx, "shop", "a.txt")
		if err == nil {
			t.Fatalf("%q: no error", tc.text)
		}
		for _, n := range named {
			if errors.Is(err, n) != (n == tc.want) {
				t.Errorf("%q: errors.Is(%v) = %v", tc.text, n, errors.Is(err, n))
			}
		}
		if tc.want == nil && !strings.Contains(err.Error(), tc.text) {
			t.Errorf("lost the reason: %v", err)
		}
	}
	c, _ := answers("gh api", "error: gh: sha wasn't supplied (HTTP 422)")
	if err := c.WriteFile(ctx, "shop", "a.txt", "m", "x", ""); !errors.Is(err, ErrConflict) {
		t.Errorf("creating a file that exists: %v", err)
	}
}

func TestRepositoryOurs(t *testing.T) {
	for description, want := range map[string]bool{Marker: true, "": false, "My shop. " + Marker: false} {
		reply, _ := json.Marshal(map[string]any{"description": description, "archived": true, "default_branch": "main"})
		c, _ := answers("repos/someone/shop", string(reply))
		got, err := c.Repository(ctx, "shop")
		if err != nil || got != (Repo{Ours: want, Archived: true, Branch: "main"}) {
			t.Errorf("%q: %+v, %v", description, got, err)
		}
	}
}

func TestCreateRepository(t *testing.T) {
	for _, branch := range []string{"main", "master"} {
		c, f := answers("user/repos", `{"default_branch":"`+branch+`"}`)
		if err := c.CreateRepository(ctx, "shop"); err != nil {
			t.Fatal(err)
		}
		var body map[string]any
		if err := json.Unmarshal([]byte(f.Calls[0].Stdin), &body); err != nil {
			t.Fatal(err)
		}
		if body["name"] != "shop" || body["description"] != Marker || body["auto_init"] != true || body["private"] != false {
			t.Errorf("body: %v", body)
		}
		renamed := len(f.Calls) == 2 && strings.Contains(line(f.Calls[1]), "branches/master/rename") && strings.Contains(f.Calls[1].Stdin, `"main"`)
		if renamed != (branch == "master") {
			t.Errorf("%s: calls %v", branch, f.Calls)
		}
	}
}

func TestCommitFiles(t *testing.T) {
	c, f := answers("git/ref/heads/main", `{"object":{"sha":"abc"}}`, "graphql", `{"data":{}}`)
	if err := c.CommitFiles(ctx, "shop", "Add it", map[string]string{"b.txt": "two\n", "a.txt": "one\n"}); err != nil {
		t.Fatal(err)
	}
	last := f.Calls[len(f.Calls)-1]
	if len(f.Calls) != 3 || !strings.HasPrefix(line(last), "gh api graphql") || strings.Contains(line(last), "one") {
		t.Fatalf("calls: %v", f.Calls)
	}
	var body struct {
		Variables struct {
			Input struct {
				ExpectedHeadOid string
				Message         struct{ Headline string }
				Branch          struct{ RepositoryNameWithOwner, BranchName string }
				FileChanges     struct {
					Additions []struct{ Path, Contents string }
				}
			}
		}
	}
	if err := json.Unmarshal([]byte(last.Stdin), &body); err != nil {
		t.Fatal(err)
	}
	in := body.Variables.Input
	if in.ExpectedHeadOid != "abc" || in.Message.Headline != "Add it" || in.Branch.RepositoryNameWithOwner != "someone/shop" || in.Branch.BranchName != "main" {
		t.Errorf("input: %+v", in)
	}
	want := base64.StdEncoding.EncodeToString([]byte("one\n"))
	if a := in.FileChanges.Additions; len(a) != 2 || a[0].Path != "a.txt" || a[0].Contents != want {
		t.Errorf("files: %+v", a)
	}
}

// The rename after creating a repository may not have happened.
func TestCommitFilesFinishesRename(t *testing.T) {
	c, f := answers("rename", "{}", "git/ref", `{"object":{"sha":"abc"}}`, "graphql", "{}", "repos/someone/shop", `{"default_branch":"master"}`)
	if err := c.CommitFiles(ctx, "shop", "Add it", nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(line(f.Calls[1]), "branches/master/rename") {
		t.Errorf("calls: %v", f.Calls)
	}
}

func TestReadAndWriteFile(t *testing.T) {
	// GitHub breaks base64 into lines.
	c, f := answers("-X PUT", "{}", "contents/deploy/values.yaml", `{"sha":"s1","content":"aGVs\nbG8=\n"}`)
	file, err := c.ReadFile(ctx, "shop", "deploy/values.yaml")
	if err != nil || file != (File{Text: "hello", SHA: "s1"}) {
		t.Fatalf("%+v, %v", file, err)
	}
	if err := c.WriteFile(ctx, "shop", "deploy/values.yaml", "Change", "bye", "s1"); err != nil {
		t.Fatal(err)
	}
	var body map[string]string
	_ = json.Unmarshal([]byte(f.Calls[1].Stdin), &body)
	if body["sha"] != "s1" || body["message"] != "Change" || body["branch"] != "main" || body["content"] != "Ynll" {
		t.Errorf("body: %v", body)
	}
}

func TestVersions(t *testing.T) {
	c, _ := answers("graphql", `{"data":{"repository":{"object":{"history":{"nodes":[
		{"file":{"object":{"text":"image:\n  tag: \"C\" # written by the release workflow\n"}}},
		{"file":{"object":{"text":"image:\n  tag: B\n"}}},
		{"file":null},
		{"file":{"object":{"text":"image:\n  tag: A\n"}}},
		{"file":{"object":{"text":"image:\n  tag: \"\"\n"}}}]}}}}}`)
	got, err := c.Versions(ctx, "shop")
	if want := []string{"A", "B", "C"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("got %v, %v", got, err)
	}
}

func TestServices(t *testing.T) {
	c, _ := answers("contents/services", `[{"name":"demo-shop.yaml"},{"name":"README.md"}]`)
	if got, err := c.Services(ctx); err != nil || !slices.Equal(got, []string{"demo-shop"}) {
		t.Errorf("got %v, %v", got, err)
	}
	c, _ = answers("contents/services", "error: gh: Not Found (HTTP 404)")
	if got, err := c.Services(ctx); err != nil || len(got) != 0 {
		t.Errorf("no folder: %v, %v", got, err)
	}
}

func TestLatestBuild(t *testing.T) {
	c, _ := answers("deploy.yml/runs", `{"workflow_runs":[]}`)
	if got, err := c.LatestBuild(ctx, "shop"); err != nil || got != nil {
		t.Errorf("none yet: %v, %v", got, err)
	}
	c, f := answers("deploy.yml/runs", `{"workflow_runs":[{"id":7,"status":"completed","conclusion":"failure","html_url":"https://x"}]}`)
	got, err := c.LatestBuild(ctx, "shop")
	if err != nil || got == nil || *got != (Build{7, "completed", "failure", "https://x"}) {
		t.Fatalf("%+v, %v", got, err)
	}
	if err := c.RetryBuild(ctx, "shop", 7); err != nil || !strings.Contains(line(f.Calls[1]), "actions/runs/7/rerun-failed-jobs") {
		t.Errorf("%v, %v", f.Calls, err)
	}
}

func TestArchiveAndDeleteFile(t *testing.T) {
	c, f := answers()
	if err := errors.Join(c.Archive(ctx, "shop"), c.DeleteFile(ctx, "state", "a.yaml", "Remove", "s1")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(line(f.Calls[0]), "-X PATCH repos/someone/shop") || f.Calls[0].Stdin != `{"archived":true}` {
		t.Errorf("archive: %+v", f.Calls[0])
	}
	if !strings.Contains(line(f.Calls[1]), "-X DELETE repos/someone/state/contents/a.yaml") {
		t.Errorf("delete: %+v", f.Calls[1])
	}
}

func TestLoginAndCommitOf(t *testing.T) {
	c, f := answers("gh api user", `{"login":"someone"}`, "commits/v1", `{"sha":"abc"}`)
	if login, err := Login(ctx, f); err != nil || login != "someone" {
		t.Errorf("%q, %v", login, err)
	}
	if sha, err := c.CommitOf(ctx, "launchpad", "v1"); err != nil || sha != "abc" {
		t.Errorf("%q, %v", sha, err)
	}
}
