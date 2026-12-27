package github

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"sigs.k8s.io/yaml"

	"github.com/tonyadhikary/launchpad/internal/run"
)

// Marker is the description of every repository that Launchpad creates. It is
// set in the same request, so a repository without it is somebody else's work.
const Marker = "Created with Launchpad"

// StateRepo lists the services that should be running.
const StateRepo = "launchpad-state"

const valuesFile = "deploy/values.yaml"

var (
	ErrNotFound    = errors.New("not found on GitHub")
	ErrConflict    = errors.New("the file changed in the meantime")
	ErrSignedOut   = errors.New("the GitHub CLI is not signed in. Run: gh auth login -s workflow")
	ErrUnreachable = errors.New("GitHub cannot be reached right now. Check your internet connection and try again")
)

// Client works on the owner's repositories through the GitHub CLI, so
// Launchpad never sees the sign-in itself.
type Client struct {
	Run   run.Runner
	Owner string
}

type Repo struct {
	Ours, Archived bool
	Branch         string
}

type File struct{ Text, SHA string }

type Build struct {
	ID                      int64
	Status, Conclusion, URL string
}

func Login(ctx context.Context, r run.Runner) (string, error) {
	var user struct{ Login string }
	err := api(ctx, r, "GET", "user", nil, &user)
	return user.Login, err
}

func (c Client) Repository(ctx context.Context, name string) (Repo, error) {
	var r struct {
		Description   string
		Archived      bool
		DefaultBranch string `json:"default_branch"`
	}
	err := c.api(ctx, "GET", name, "", nil, &r)
	return Repo{Ours: r.Description == Marker, Archived: r.Archived, Branch: r.DefaultBranch}, err
}

// CreateRepository makes a public repository with a first commit, because the
// other calls need a branch to exist.
func (c Client) CreateRepository(ctx context.Context, name string) error {
	var made struct {
		DefaultBranch string `json:"default_branch"`
	}
	body := map[string]any{"name": name, "description": Marker, "auto_init": true, "private": false}
	if err := api(ctx, c.Run, "POST", "user/repos", body, &made); err != nil {
		return err
	}
	return c.useMain(ctx, name, made.DefaultBranch)
}

// useMain renames the first branch. People can choose another default name in
// their GitHub settings.
func (c Client) useMain(ctx context.Context, repo, branch string) error {
	if branch == "main" || branch == "" {
		return nil
	}
	return c.api(ctx, "POST", repo, "/branches/"+branch+"/rename", map[string]any{"new_name": "main"}, nil)
}

// CommitFiles writes all files to main as one commit.
func (c Client) CommitFiles(ctx context.Context, repo, message string, files map[string]string) error {
	info, err := c.Repository(ctx, repo)
	if err != nil {
		return err
	}
	if err := c.useMain(ctx, repo, info.Branch); err != nil {
		return err
	}
	var ref struct{ Object struct{ SHA string } }
	if err := c.api(ctx, "GET", repo, "/git/ref/heads/main", nil, &ref); err != nil {
		return err
	}
	type addition struct {
		Path     string `json:"path"`
		Contents string `json:"contents"`
	}
	var additions []addition
	for path, text := range files {
		additions = append(additions, addition{path, base64.StdEncoding.EncodeToString([]byte(text))})
	}
	slices.SortFunc(additions, func(a, b addition) int { return strings.Compare(a.Path, b.Path) })
	return api(ctx, c.Run, "POST", "graphql", map[string]any{
		"query": "mutation($input: CreateCommitOnBranchInput!) { createCommitOnBranch(input: $input) { commit { oid } } }",
		"variables": map[string]any{"input": map[string]any{
			"branch":          map[string]any{"repositoryNameWithOwner": c.Owner + "/" + repo, "branchName": "main"},
			"message":         map[string]any{"headline": message},
			"expectedHeadOid": ref.Object.SHA,
			"fileChanges":     map[string]any{"additions": additions},
		}},
	}, nil)
}

func (c Client) ReadFile(ctx context.Context, repo, path string) (File, error) {
	var f struct{ Content, SHA string }
	if err := c.api(ctx, "GET", repo, "/contents/"+path+"?ref=main", nil, &f); err != nil {
		return File{}, err
	}
	text, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(f.Content, "\n", ""))
	if err != nil {
		return File{}, fmt.Errorf("reading %s: %w", path, err)
	}
	return File{Text: string(text), SHA: f.SHA}, nil
}

// WriteFile replaces the file with the given sha, or creates it when sha is
// empty. It fails with ErrConflict when somebody else was faster.
func (c Client) WriteFile(ctx context.Context, repo, path, message, text, sha string) error {
	body := map[string]any{"message": message, "branch": "main", "content": base64.StdEncoding.EncodeToString([]byte(text))}
	if sha != "" {
		body["sha"] = sha
	}
	err := c.api(ctx, "PUT", repo, "/contents/"+path, body, nil)
	if err != nil && sha == "" && strings.Contains(err.Error(), "HTTP 422") {
		return fmt.Errorf("%w (%w)", ErrConflict, err)
	}
	return err
}

func (c Client) DeleteFile(ctx context.Context, repo, path, message, sha string) error {
	return c.api(ctx, "DELETE", repo, "/contents/"+path, map[string]any{"message": message, "branch": "main", "sha": sha}, nil)
}

// Services lists the names in the state repository.
func (c Client) Services(ctx context.Context) ([]string, error) {
	var files []struct{ Name string }
	err := c.api(ctx, "GET", StateRepo, "/contents/services?ref=main", nil, &files)
	if errors.Is(err, ErrNotFound) {
		return nil, nil // Git keeps no empty folders
	}
	var names []string
	for _, f := range files {
		if name, ok := strings.CutSuffix(f.Name, ".yaml"); ok {
			names = append(names, name)
		}
	}
	return names, err
}

// LatestBuild returns nil when nothing has been built yet.
func (c Client) LatestBuild(ctx context.Context, repo string) (*Build, error) {
	var list struct {
		Runs []struct {
			ID                 int64
			Status, Conclusion string
			URL                string `json:"html_url"`
		} `json:"workflow_runs"`
	}
	err := c.api(ctx, "GET", repo, "/actions/workflows/deploy.yml/runs?branch=main&per_page=1", nil, &list)
	if err != nil || len(list.Runs) == 0 {
		return nil, err
	}
	r := list.Runs[0]
	return &Build{r.ID, r.Status, r.Conclusion, r.URL}, nil
}

func (c Client) RetryBuild(ctx context.Context, repo string, id int64) error {
	return c.api(ctx, "POST", repo, "/actions/runs/"+strconv.FormatInt(id, 10)+"/rerun-failed-jobs", nil, nil)
}

// Versions returns the last versions that Git named, oldest first. The first
// commit of a service names none.
func (c Client) Versions(ctx context.Context, repo string) ([]string, error) {
	var reply struct {
		Data struct {
			Repository struct {
				Object struct {
					History struct {
						Nodes []struct {
							File *struct{ Object struct{ Text string } }
						}
					}
				}
			}
		}
	}
	err := api(ctx, c.Run, "POST", "graphql", map[string]any{
		"query": `query($owner: String!, $name: String!, $path: String!) { repository(owner: $owner, name: $name) {
			object(expression: "main") { ... on Commit { history(first: 30, path: $path) { nodes {
				file(path: $path) { object { ... on Blob { text } } } } } } } } }`,
		"variables": map[string]any{"owner": c.Owner, "name": repo, "path": valuesFile},
	}, &reply)
	if err != nil {
		return nil, err
	}
	var versions []string
	for _, n := range reply.Data.Repository.Object.History.Nodes {
		if n.File == nil {
			continue
		}
		tag, err := Tag(n.File.Object.Text)
		if err != nil {
			return nil, err
		}
		if tag != "" {
			versions = append(versions, tag)
		}
	}
	slices.Reverse(versions)
	return versions, nil
}

// Tag reads the version from the text of deploy/values.yaml.
func Tag(values string) (string, error) {
	var v struct{ Image struct{ Tag string } }
	if err := yaml.Unmarshal([]byte(values), &v); err != nil {
		return "", fmt.Errorf("reading %s: %w", valuesFile, err)
	}
	return v.Image.Tag, nil
}

func (c Client) CommitOf(ctx context.Context, repo, ref string) (string, error) {
	var commit struct{ SHA string }
	err := c.api(ctx, "GET", repo, "/commits/"+ref, nil, &commit)
	return commit.SHA, err
}

func (c Client) Archive(ctx context.Context, repo string) error {
	return c.api(ctx, "PATCH", repo, "", map[string]any{"archived": true}, nil)
}

func (c Client) api(ctx context.Context, method, repo, path string, body, reply any) error {
	return api(ctx, c.Run, method, "repos/"+c.Owner+"/"+repo+path, body, reply)
}

func api(ctx context.Context, r run.Runner, method, path string, body, reply any) error {
	cmd := run.Cmd{Name: "gh", Args: []string{"api", path}, Timeout: 30 * time.Second}
	if method != "GET" {
		cmd.Args = []string{"api", "-X", method, path}
	}
	if path == "graphql" {
		cmd.Args = []string{"api", "graphql"}
	}
	if body != nil {
		text, err := json.Marshal(body)
		if err != nil {
			return err
		}
		cmd.Args = append(cmd.Args, "--input", "-")
		cmd.Stdin = string(text)
	}
	out, err := r.Run(ctx, cmd)
	if err != nil {
		return named(ctx, err)
	}
	if reply == nil {
		return nil
	}
	if err := json.Unmarshal([]byte(out), reply); err != nil {
		return fmt.Errorf("reading GitHub's answer: %w", err)
	}
	return nil
}

// unreachable matches everything that may go away by itself.
var unreachable = regexp.MustCompile(`HTTP 5\d\d|(dial|read|write) tcp|no such host|error connecting|connection reset|EOF`)

// named turns the text of a gh error into one of the errors above.
func named(ctx context.Context, err error) error {
	text := err.Error()
	switch {
	case ctx.Err() != nil:
		return err
	case strings.Contains(text, "HTTP 404"):
		return fmt.Errorf("%w (%w)", ErrNotFound, err)
	case strings.Contains(text, "HTTP 401"), strings.Contains(text, "gh auth login"):
		return fmt.Errorf("%w (%w)", ErrSignedOut, err)
	case strings.Contains(text, "HTTP 409"):
		return fmt.Errorf("%w (%w)", ErrConflict, err)
	case errors.Is(err, run.ErrTimeout), unreachable.MatchString(text):
		return fmt.Errorf("%w (%w)", ErrUnreachable, err)
	}
	return err
}
