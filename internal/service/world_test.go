package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tonyadhikary/launchpad/internal/github"
	"github.com/tonyadhikary/launchpad/internal/platform"
	"github.com/tonyadhikary/launchpad/internal/run"
)

var ctx = context.Background()

type fakeRepo struct {
	description string
	archived    bool
	files       map[string]string
	tags        []string // every version that Git named, oldest first
	commits     []string
	build       string // "", running, success or failure
	buildFails  int    // how many builds will fail
	retries     int
}

// world stands in for GitHub and the cluster, through the commands that reach
// them. It remembers what was changed.
type world struct {
	t       *testing.T
	repos   map[string]*fakeRepo
	apps    map[string]string // what the cluster runs: service to version
	broken  map[string]string // versions that never start, and why
	off     bool              // the cluster is stopped
	extra   []string          // more pods, as kubectl prints them
	refused string            // why Argo CD cannot use the settings
	custom  *fakeRelease      // what Argo Rollouts knows of demo-shop, instead of a plain release
	runs    []string          // the checks of earlier releases
	pod     []string          // the pods of demo-shop, instead of those that follow from apps

	returned map[string]bool // versions that rollback returned to without checks
	promoted []string        // the same, in order

	rolloutsErr error // Argo Rollouts cannot be asked

	calls   []string
	writes  []string
	failAt  int  // this call fails, counted from 1
	tooLate bool // it fails after its work was done, as when an answer gets lost
	before  func(line string)
}

func newWorld(t *testing.T) *world {
	oldEvery, oldLimits := every, limits
	every, limits = time.Millisecond, waits{build: 300 * time.Millisecond, noBuild: 100 * time.Millisecond, live: 300 * time.Millisecond}
	t.Cleanup(func() { every, limits = oldEvery, oldLimits })
	return &world{
		t: t,
		repos: map[string]*fakeRepo{
			"launchpad-state": {files: map[string]string{"services/demo-shop.yaml": entry("someone", "demo-shop")}},
			"launchpad":       {files: map[string]string{}},
			"demo-shop":       {files: map[string]string{"deploy/values.yaml": "image:\n  tag: d1\n"}, tags: []string{"d1"}},
		},
		apps:   map[string]string{"demo-shop": "d1"},
		broken: map[string]string{},

		returned: map[string]bool{},
	}
}

func (w *world) manager() Manager {
	return Manager{
		GitHub:     github.Client{Run: w, Owner: "someone"},
		Platform:   platform.Platform{Run: w, Owner: "someone"},
		Release:    "v0.3.1",
		CheckToken: func(context.Context) error { return nil },
		Get: func(_ context.Context, name string) (string, error) {
			if v, ok := w.apps[name]; ok && !w.off {
				return v, nil
			}
			return "", errors.New("404")
		},
		Confirm: func(string) bool { return true },
		Say:     func(string) {},
	}
}

func (w *world) Has(string) bool { return true }

func (w *world) Run(_ context.Context, c run.Cmd) (string, error) {
	line := c.Name + " " + strings.Join(c.Args, " ")
	w.calls = append(w.calls, line)
	if w.before != nil {
		w.before(line)
	}
	lost := errors.New("connection reset")
	if len(w.calls) == w.failAt && !w.tooLate {
		return "", lost
	}
	out, err := "", error(nil)
	if c.Name == "gh" {
		out, err = w.gh(c)
	} else {
		out, err = w.kubectl(line)
	}
	if len(w.calls) == w.failAt {
		return "", lost
	}
	return out, err
}

var errMissing = errors.New("gh: Not Found (HTTP 404)")

func (w *world) gh(c run.Cmd) (string, error) {
	method, args := "GET", c.Args[1:]
	if args[0] == "-X" {
		method, args = args[1], args[2:]
	}
	var body map[string]any
	if c.Stdin != "" {
		if err := json.Unmarshal([]byte(c.Stdin), &body); err != nil {
			w.t.Fatal(err)
		}
	}
	target := args[0]
	if target == "graphql" && strings.Contains(c.Stdin, "mutation") {
		method = "POST"
	}
	if method != "GET" {
		w.writes = append(w.writes, method+" "+target)
	}
	switch target {
	case "graphql":
		return w.graphql(c.Stdin)
	case "user/repos":
		name := body["name"].(string)
		if w.repos[name] != nil {
			return "", errors.New("gh: name already exists on this account (HTTP 422)")
		}
		w.repos[name] = &fakeRepo{description: body["description"].(string), files: map[string]string{}, commits: []string{"Initial commit"}}
		return `{"default_branch":"main"}`, nil
	}

	rest := strings.TrimPrefix(target, "repos/someone/")
	name, rest, _ := strings.Cut(rest, "/")
	repo := w.repos[name]
	if repo == nil {
		return "", errMissing
	}
	rest, _, _ = strings.Cut(rest, "?")
	if repo.archived && method != "GET" {
		return "", errors.New("gh: Repository was archived so is read-only. (HTTP 403)")
	}
	switch {
	case rest == "" && method == "PATCH":
		repo.archived = true
		return "{}", nil
	case rest == "":
		return asJSON(map[string]any{"description": repo.description, "archived": repo.archived, "default_branch": "main"}), nil
	case strings.HasPrefix(rest, "commits/"):
		return `{"sha":"` + strings.Repeat("c", 40) + `"}`, nil
	case rest == "git/ref/heads/main":
		return `{"object":{"sha":"head"}}`, nil
	case strings.HasSuffix(rest, "/runs"):
		return repo.latestBuild(), nil
	case strings.HasSuffix(rest, "/rerun-failed-jobs"):
		repo.build = "running"
		repo.retries++
		return "", nil
	case strings.HasPrefix(rest, "contents/"):
		return repo.contents(method, strings.TrimPrefix(rest, "contents/"), body)
	}
	w.t.Fatalf("the stand-in does not know %s %s", method, target)
	return "", nil
}

func (r *fakeRepo) latestBuild() string {
	if r.build == "" {
		return `{"workflow_runs":[]}`
	}
	status, conclusion := "completed", r.build
	if r.build == "running" {
		// The next question finds it finished.
		status, conclusion = "in_progress", ""
		r.build = "success"
		if r.buildFails > 0 {
			r.buildFails--
			r.build = "failure"
		} else {
			r.setTag("v1")
		}
	}
	return fmt.Sprintf(`{"workflow_runs":[{"id":1,"status":%q,"conclusion":%q,"html_url":"https://github.com/build/1"}]}`, status, conclusion)
}

func (r *fakeRepo) setTag(tag string) {
	old, _ := github.Tag(r.files["deploy/values.yaml"])
	if old == tag {
		return
	}
	text := r.files["deploy/values.yaml"]
	if old == "" {
		text = strings.Replace(text, `tag: ""`, "tag: "+tag, 1)
	} else {
		text = strings.Replace(text, old, tag, 1)
	}
	r.files["deploy/values.yaml"] = text
	r.tags = append(r.tags, tag)
}

func (r *fakeRepo) contents(method, file string, body map[string]any) (string, error) {
	text, exists := r.files[file]
	sha := "sha-" + text
	switch method {
	case "GET":
		if exists {
			return asJSON(map[string]any{"sha": sha, "content": base64.StdEncoding.EncodeToString([]byte(text))}), nil
		}
		var list []map[string]string
		for f := range r.files {
			if path.Dir(f) == file {
				list = append(list, map[string]string{"name": path.Base(f)})
			}
		}
		if list == nil {
			return "", errMissing
		}
		return asJSON(list), nil
	case "PUT", "DELETE":
		given, _ := body["sha"].(string)
		if exists && given == "" {
			return "", errors.New("gh: sha wasn't supplied (HTTP 422)")
		}
		if given != "" && given != sha {
			return "", errors.New("gh: does not match (HTTP 409)")
		}
		r.commits = append(r.commits, body["message"].(string))
		if method == "DELETE" {
			delete(r.files, file)
			return "{}", nil
		}
		raw, _ := base64.StdEncoding.DecodeString(body["content"].(string))
		r.files[file] = string(raw)
		if tag, _ := github.Tag(string(raw)); file == "deploy/values.yaml" && tag != "" {
			r.tags = append(r.tags, tag)
		}
	}
	return "{}", nil
}

func (w *world) graphql(text string) (string, error) {
	var body struct {
		Variables struct {
			Name  string
			Input struct {
				Branch      struct{ RepositoryNameWithOwner string }
				Message     struct{ Headline string }
				FileChanges struct {
					Additions []struct{ Path, Contents string }
				}
			}
		}
	}
	if err := json.Unmarshal([]byte(text), &body); err != nil {
		w.t.Fatal(err)
	}
	if in := body.Variables.Input; in.Branch.RepositoryNameWithOwner != "" {
		repo := w.repos[path.Base(in.Branch.RepositoryNameWithOwner)]
		for _, f := range in.FileChanges.Additions {
			raw, _ := base64.StdEncoding.DecodeString(f.Contents)
			repo.files[f.Path] = string(raw)
		}
		repo.commits = append(repo.commits, in.Message.Headline)
		repo.build = "running"
		return `{"data":{}}`, nil
	}
	var nodes []any
	for _, tag := range slices.Backward(w.repos[body.Variables.Name].tags) {
		nodes = append(nodes, map[string]any{"file": map[string]any{"object": map[string]any{"text": "image:\n  tag: " + tag}}})
	}
	return asJSON(map[string]any{"data": map[string]any{"repository": map[string]any{"object": map[string]any{"history": map[string]any{"nodes": nodes}}}}}), nil
}

// release puts a new version into Git, as the workflow does. A reason means
// that it never starts.
func (w *world) release(name, tag, reason string) {
	if reason != "" {
		w.broken[tag] = reason
	}
	w.repos[name].setTag(tag)
	w.update(name)
}

// sync does what Argo CD does: the cluster follows Git.
func (w *world) sync() {
	listed := map[string]bool{}
	for file := range w.repos["launchpad-state"].files {
		name := strings.TrimSuffix(path.Base(file), ".yaml")
		listed[name] = true
		if _, runs := w.apps[name]; !runs {
			w.apps[name] = ""
		}
		w.update(name)
	}
	maps.DeleteFunc(w.apps, func(name, _ string) bool { return !listed[name] })
}

func (w *world) update(name string) {
	if tag, _ := github.Tag(w.repos[name].files["deploy/values.yaml"]); w.broken[tag] == "" {
		w.apps[name] = tag
	}
}

func (w *world) kubectl(line string) (string, error) {
	if w.off {
		return "", errors.New("connection refused")
	}
	words := strings.Fields(line)
	after := func(word string) string { return words[slices.Index(words, word)+1] }
	switch {
	case strings.Contains(line, "/readyz"):
		return "ok", nil
	case strings.Contains(line, "annotate applicationset services"):
		w.sync()
		return "", nil
	case strings.Contains(line, "get applicationset services"):
		return "False fine", nil
	case strings.Contains(line, "annotate application "):
		if _, runs := w.apps[after("application")]; !runs {
			return "", errors.New("not found")
		}
		w.update(after("application"))
		return "", nil
	case strings.Contains(line, "get applications "):
		var items []any
		for name := range w.apps {
			items = append(items, map[string]any{"metadata": map[string]any{"name": name}})
		}
		return asJSON(map[string]any{"items": items}), nil
	case strings.Contains(line, "get application "):
		name := after("application")
		version, runs := w.apps[name]
		if !runs {
			return "", errors.New("not found")
		}
		health := "Healthy"
		if tag, _ := github.Tag(w.repos[name].files["deploy/values.yaml"]); tag != version {
			health = "Progressing"
		}
		if w.refused != "" {
			return asJSON(map[string]any{"status": map[string]any{"sync": map[string]any{"status": "Unknown"}, "health": map[string]any{"status": "Healthy"},
				"conditions": []any{map[string]any{"type": "ComparisonError", "message": w.refused}, map[string]any{"type": "SharedResourceWarning", "message": "harmless"}}}}), nil
		}
		return `{"status":{"sync":{"status":"Synced"},"health":{"status":"` + health + `"}}}`, nil
	case strings.Contains(line, "get rollouts,replicasets,analysisruns"):
		if w.rolloutsErr != nil {
			return "", w.rolloutsErr
		}
		return w.rollouts(), nil
	case strings.Contains(line, "annotate replicaset "):
		w.returned[strings.TrimPrefix(after("replicaset"), "demo-shop-h-")] = true
		return "", nil
	case strings.Contains(line, "patch rollout "):
		if w.custom != nil {
			w.promoted = append(w.promoted, w.custom.newest)
			w.custom = &fakeRelease{stable: w.custom.newest, newest: w.custom.newest}
		}
		return "", nil
	case strings.Contains(line, "get pods"):
		return w.pods(), nil
	}
	w.t.Fatalf("the stand-in does not know %s", line)
	return "", nil
}

// rollouts tells of a finished release for what runs, and of one that waits for
// its first copy otherwise.
func (w *world) rollouts() string {
	items := slices.Clone(w.runs)
	for name, runs := range w.apps {
		if w.repos[name] == nil {
			continue
		}
		newest, _ := github.Tag(w.repos[name].files["deploy/values.yaml"])
		if w.broken[newest] == "NotApplied" {
			newest = runs
		}
		r := fakeRelease{stable: runs, newest: newest}
		if w.custom != nil {
			r = *w.custom
		}
		r.returned = w.returned
		items = append(items, r.items(name)...)
	}
	return `{"items":[` + strings.Join(items, ",") + `]}`
}

// pods lists a ready pod for what runs, and a waiting one for what does not start.
func (w *world) pods() string {
	if w.pod != nil {
		return `{"items":[` + strings.Join(w.pod, ",") + `]}`
	}
	var items []any
	add := func(name, version string, ready bool, state map[string]any) {
		items = append(items, map[string]any{
			"metadata": map[string]any{"labels": map[string]any{"app.kubernetes.io/name": name, "rollouts-pod-template-hash": "h-" + version}},
			"spec":     map[string]any{"containers": []any{map[string]any{"image": "ghcr.io/someone/" + name + ":" + version}}},
			"status":   map[string]any{"containerStatuses": []any{map[string]any{"ready": ready, "state": state}}},
		})
	}
	for name, version := range w.apps {
		if w.repos[name] == nil {
			continue
		}
		if version != "" {
			add(name, version, true, map[string]any{"running": map[string]any{}})
		}
		if tag, _ := github.Tag(w.repos[name].files["deploy/values.yaml"]); tag != version {
			state := map[string]any{"waiting": map[string]any{"reason": w.broken[tag]}}
			switch w.broken[tag] {
			case "Starting":
				state = map[string]any{"running": map[string]any{"startedAt": time.Now()}}
			case "Unhealthy":
				state = map[string]any{"running": map[string]any{"startedAt": time.Now().Add(-time.Hour)}}
			case "Error":
				state = map[string]any{"terminated": map[string]any{"reason": "Error"}}
			case "NotApplied":
				continue
			}
			add(name, tag, false, state)
		}
	}
	for _, text := range w.extra {
		items = append(items, json.RawMessage(text))
	}
	return asJSON(map[string]any{"items": items})
}

func asJSON(v any) string {
	out, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(out)
}
