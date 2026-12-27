# Stage 2: Platform Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `launchpad new`, `status`, `rollback` and `delete` work for a fresh service, an interrupted `new` recovers, and every service has two alerts that reach Discord.

**Architecture:** GitHub is the only record of what should run. The new commands read and write it through `gh api`, then ask Argo CD to look again. Each step of `new` first checks whether it is already done, so running it again continues. A Python template is built into the Go program. Alerts come from the shared chart.

**Tech Stack:** As in stage 1, plus Alertmanager and a Discord webhook.

**Spec:** `docs/superpowers/specs/2026-12-27-launchpad-design.md`

## Global Constraints

- Windows 11, Docker Desktop. Whole cluster uses 6 GB or less. Stage 1 measured 4.1 to 4.3 GB.
- Everything listens only on `127.0.0.1`, web port **8080**. The command connects to `127.0.0.1` and names the service in the `Host` header.
- Every `kubectl` and `helm` call names the context `k3d-launchpad`.
- The package token and the Discord webhook never appear in Git, logs, error messages or command arguments. Go's HTTP errors contain the address, and the webhook's address is the secret, so those errors are never passed on.
- `new` and `delete` ask first, and anything except a clear yes means no. `--yes` skips the question.
- `delete` never deletes code or a repository. It archives.
- Service names: 3 to 40 characters, `^[a-z][a-z0-9-]{1,38}[a-z0-9]$`. Reserved: `grafana`, `argocd`, `monitoring`, `launchpad`, `launchpad-state`.
- Every failure says which step failed, why, and what to do next.
- Git commits and pull requests carry no AI attribution lines.
- Pushing, tagging, and creating repositories need the owner's yes first.
- Work on branch `stage-2-platform`. Commit after each task.
- Test first: every test is seen failing before its code is written.

New pinned versions. Everything else stays as in the stage 1 plan.

| Item | Version |
|---|---|
| Alertmanager | v0.35.1, chosen by the monitoring chart |
| Azure/setup-helm v5.1.0 | commit `2f5e7bc67f1f9972ab16657bb795f36d8f04de0e` |
| Python image | `python:3.13-slim@sha256:8ecf205d1da0963036b80808e1d91b2a92c6eb305ecf9e663b5b4934e33d0f1f` |
| Launchpad release | `v0.2.0` |

## Checked before writing this plan

- One GraphQL call returns the last 30 versions of `deploy/values.yaml`. The first one has an **empty** tag.
- GitHub's `createCommitOnBranch` writes many files as one commit, but needs a branch to exist. A repository created with `auto_init` has one.
- `gh` reports `HTTP 404` and `HTTP 401` in its error text. Without a connection the text has no `HTTP`.
- Asking Argo CD to refresh an application (annotation `argocd.argoproj.io/refresh=normal`) skips its 60-second memory. `argocd.argoproj.io/application-set-refresh=true` does the same for the service list.
- Argo CD removes a service's parts when its entry disappears, because the applications carry the `resources-finalizer`.
- The monitoring chart accepts a whole Alertmanager configuration from our own Secret (`useExistingSecret`, `configSecret`).
- A Discord webhook can be checked with a GET, which posts nothing.

## Review Focus

1. `new` stops at any step, or GitHub did the work but its answer was lost: running it again finishes, with one repository and one entry. (Task 5)
2. The name belongs to an unrelated repository of the owner: `new` and `delete` refuse and change nothing in it. (Tasks 5 and 8)
3. `rollback` after an earlier rollback, or after a release that never started: never back to a version that was already rejected. (Task 7)
4. The package token has expired, so images cannot be downloaded: `status` and `up` name the token as the cause. (Tasks 4 and 6)
5. A release writes the version while `rollback` is deciding: neither overwrites the other unnoticed. (Tasks 1 and 7)

## Files

```text
internal/github/repos.go          repositories, files, builds and version history, through gh
internal/github/webhook.go        checks a Discord webhook
internal/service/name.go          rules for names
internal/service/new.go           the steps of new
internal/service/status.go        what runs, what should run, and why they differ
internal/service/rollback.go      chooses and writes the earlier version
internal/service/delete.go        stops and archives
internal/cli/{new,status,rollback,delete}.go   flags, questions and printing only
internal/platform/alerts.go       Alertmanager's Secret
internal/platform/apps.go         refresh, retry and read Argo CD applications
template/template.go, template/python/   the built-in service
chart/templates/prometheusrule.yaml      two alerts per service
```

---

### Task 1: GitHub calls

**Files:** Create `internal/github/repos.go`, `internal/github/repos_test.go`

**Interfaces:**
- Consumes: `run.Runner`, `run.Cmd`, `run.Fake`
- Produces:

```go
const Marker = "Created with Launchpad" // the description of every repository that new creates

var (
	ErrNotFound    = errors.New("not found on GitHub")
	ErrConflict    = errors.New("the file changed in the meantime")
	ErrSignedOut   = errors.New("the GitHub CLI is not signed in. Run: gh auth login -s workflow")
	ErrUnreachable = errors.New("GitHub cannot be reached. Check your internet connection")
)

type Client struct { Run run.Runner; Owner string }
type Repo struct { Ours, Archived bool; Branch string }
type File struct { Text, SHA string }
type Build struct { ID int64; Status, Conclusion, URL string }

func Login(ctx context.Context, r run.Runner) (string, error)
func (c Client) Repository(ctx context.Context, name string) (Repo, error)
func (c Client) CreateRepository(ctx context.Context, name string) error
func (c Client) CommitFiles(ctx context.Context, repo, message string, files map[string]string) error
func (c Client) ReadFile(ctx context.Context, repo, path string) (File, error)
func (c Client) WriteFile(ctx context.Context, repo, path, message, text, sha string) error // sha "" creates
func (c Client) DeleteFile(ctx context.Context, repo, path, message, sha string) error
func (c Client) Services(ctx context.Context) ([]string, error)
func (c Client) LatestBuild(ctx context.Context, repo string) (*Build, error) // nil: none yet
func (c Client) RetryBuild(ctx context.Context, repo string, id int64) error
func (c Client) Versions(ctx context.Context, repo string) ([]string, error) // oldest first, no empty ones
func (c Client) CommitOf(ctx context.Context, repo, ref string) (string, error)
func (c Client) Archive(ctx context.Context, repo string) error
```

- [ ] **Step 1: Write the failing tests**
  - `TestErrorsAreNamed`: error text with `HTTP 404`, `HTTP 401`, `HTTP 409`, and with no `HTTP`, become `ErrNotFound`, `ErrSignedOut`, `ErrConflict`, `ErrUnreachable` under `errors.Is`. `HTTP 422` when creating a file (sha `""`) is `ErrConflict`. `HTTP 500` keeps its text and is none of them.
  - `TestRepositoryOurs`: only a description equal to `Marker` gives `Ours`.
  - `TestCreateRepository`: the body is `{"name":…,"description":Marker,"auto_init":true,"private":false}`. When the new default branch is not `main`, it is renamed to `main`.
  - `TestCommitFiles`: one GraphQL call, contents in base64, `expectedHeadOid` taken from the branch, and everything sent through stdin.
  - `TestVersions`: with the answers `C, B, A, ""` (newest first) it returns `A, B, C`. Quoted and unquoted tags both work.
  - `TestServices`: `demo-shop.yaml` and `README.md` give only `demo-shop`. A missing folder gives an empty list, because Git drops empty folders.
- [ ] **Step 2:** Run `go test ./internal/github`. Expected: FAIL, undefined names.
- [ ] **Step 3: Implement.** Every call is `gh api …`, with bodies through `--input -`. `Versions` uses `history(first: 30, path: "deploy/values.yaml")` with `file(path:)`.
- [ ] **Step 4:** Run `go test ./internal/github`. Expected: PASS.
- [ ] **Step 5:** Commit: `Add the GitHub calls that services need`

### Task 2: Names and the Python template

**Files:** Create `internal/service/name.go`, `name_test.go`, `template/template.go`, `template/template_test.go`, `template/python/**`, `internal/tools/render/main.go`. Modify `.github/workflows/ci.yml`.

**Interfaces:**
- Produces:

```go
func CheckName(name string) error                       // package service
type Values struct { Name, Owner, WorkflowRef string }  // package template
func Render(kind string, v Values) (map[string]string, error) // path to contents
```

The template is the demo shop without its products: `/`, `/healthz`, `/metrics`, `metrics.py` unchanged, tests, Dockerfile, README, `deploy/values.yaml`, `.github/workflows/deploy.yml`, `.github/dependabot.yml`. It is a working service called `my-service`. `Render` replaces `my-service`, `my-owner` and `my-ref`, and nothing else.

- `deploy/values.yaml` starts with `tag: ""`. The release workflow fills it.
- `deploy.yml` calls `my-owner/launchpad/.github/workflows/service.yml@my-ref # v0.2.0`. `my-ref` becomes a full commit ID, because the design pins by commit.
- `requirements.txt` lists every package with its version, also the indirect ones. The image is pinned by digest.
- `dependabot.yml` proposes updates monthly in one group per kind (pip, docker, github-actions). Without it, exact pins would only grow old.

- [ ] **Step 1: Write the failing tests**
  - `TestCheckName`: accepts `abc`, `payments-api` and 40 characters. Refuses `ab`, 41 characters, `Payments`, `-a1`, `a1-`, `1ab`, `a_b`, `""` and all five reserved names. Each message states the rule that was broken.
  - `TestNameRuleMatchesChart`: the pattern equals the one in `chart/values.schema.json`.
  - `TestRender`: no `my-service`, `my-owner` or `my-ref` is left in any path or file. `.gitignore`, `.dockerignore`, `.gitattributes` and `.github/workflows/deploy.yml` are present. No file contains `\r`.
  - `TestRenderedValuesFitChart`: the rendered values with a tag filled in pass `helm template`.
  - `TestRenderUnknownKind`: the error names `python` as the only choice.
- [ ] **Step 2:** Run `go test ./internal/service ./template`. Expected: FAIL, undefined names.
- [ ] **Step 3: Implement.** Embed with `//go:embed all:python`, because plain embedding skips names that start with a dot. `render <name> <folder>` writes a rendered service, for CI and for trying things out.
- [ ] **Step 4:** Run the same command. Expected: PASS.
- [ ] **Step 5: Check the result as a service.** Add a CI job `template`: render `payments-api`, install, `ruff check .`, `python -m pytest`, `docker build`. Run the same locally, start the image read-only as in stage 1, and request `/`. Expected: `{"service":"payments-api","version":"dev"}`.
- [ ] **Step 6:** In the same `ci.yml`, pin Helm 4.3.3 with `Azure/setup-helm`, and add `go vet -tags e2e ./e2e`. Run actionlint. Expected: exit 0.
- [ ] **Step 7:** Commit: `Add the Python template`

### Task 3: Alerts in the chart, and a safer workflow

**Files:** Create `chart/templates/prometheusrule.yaml`. Modify `chart/chart_test.go`, `chart/Chart.yaml` (0.2.0), `.github/workflows/service.yml`, `internal/platform/manifests/dashboard.json`.

**Interfaces:**
- Produces: alerts `ServiceFailing` and `ServiceDown` with the labels `service` and `severity`, and the annotation `summary`

Limits, my call:

| Alert | Condition | For |
|---|---|---|
| `ServiceFailing` | More than 5% of requests failed over 5 minutes, and there were more than 10 requests | 1 minute |
| `ServiceDown` | `kube_deployment_status_replicas_available{namespace="services",deployment=NAME} == 0` | 2 minutes |

The minimum of 10 keeps one failed request on a quiet service from raising an alarm.

- [ ] **Step 1: Write the failing tests**
  - `TestAlerts`: two alerts, with the service's name in each query, the limits above, and a `summary` that names the service.
  - `TestAlertRules`: runs `promtool test rules` from the Prometheus image on the rendered rule. Cases: 10% failing with traffic fires; 10% failing with 5 requests does not; 1% failing does not; no copies for 3 minutes fires; no copies for 1 minute does not. Skipped with a message when Docker is not running, never in CI.
- [ ] **Step 2:** Run `go test ./chart`. Expected: FAIL, no PrometheusRule.
- [ ] **Step 3:** Write the template. Prometheus' own `{{ }}` must survive Helm.
- [ ] **Step 4:** Run `go test ./chart` and `helm lint`. Expected: PASS.
- [ ] **Step 5: Split the workflow's first job.** `test` has only `contents: read` and runs the service's own code. `build` needs `test`, has `packages: write`, and runs none of that code outside the image build, which gets no credentials. `release` stays as it is. Run actionlint. Expected: exit 0.
- [ ] **Step 6:** Shorten the dashboard's version to 7 characters with `label_replace(app_info{…},"short","$1","version","(.{7}).*")`. `TestDashboardUsesMetricsThatServicesHave` still passes.
- [ ] **Step 7:** Commit: `Add two alerts per service and split the build job`

### Task 4: Discord, and a better `up`

**Files:** Create `internal/github/webhook.go`, `internal/platform/alerts.go`, `internal/platform/apps.go`, and their tests. Modify `internal/platform/{monitoring,services}.go`, `manifests/{monitoring,services}.yaml`, `internal/cli/up.go`, `internal/cluster/cluster.go`, `internal/github/token.go`.

**Interfaces:**
- Consumes: `github.Login`, `Client.Services`
- Produces:

```go
var ErrBadToken = errors.New("GitHub says this token is wrong or expired")  // from Check

func CheckWebhook(ctx context.Context, address string) error                // package github
func (p Platform) HasAlertSettings(ctx context.Context) (bool, error)
func (p Platform) StoreAlertSettings(ctx context.Context, webhook string) error // "" means no Discord
func (p Platform) StoredToken(ctx context.Context) (string, error)          // "" when none
func (p Platform) RefreshApp(ctx context.Context, name string) error
func (p Platform) RefreshServiceList(ctx context.Context) error
func (p Platform) RetryIfFailed(ctx context.Context, name string) error
```

`up` changes:

| Now | After |
|---|---|
| Accepts a stored token without checking it | Checks it. An expired one is explained and asked for again. If GitHub cannot be reached, it carries on and says so |
| Accepts a token of any account | Refuses one whose account is not the signed-in one, ignoring case |
| Offline looks like signed out | Uses `ErrSignedOut` and `ErrUnreachable` |
| Never asks for a webhook | Asks once, after the token. Enter skips Discord. `--new-webhook` replaces it |
| A failed Argo CD update stays failed | Starts it again when the last attempt has phase `Failed` or `Error` |
| Waits on a condition that may be old | Waits until Argo CD has one application per file in `launchpad-state` |

Alertmanager's whole configuration lives in the Secret `alertmanager-launchpad`, key `alertmanager.yaml`, in the namespace `monitoring`. With a webhook it groups by service, repeats every 4 hours and also reports the end of an alert. Without one it sends nothing.

- [ ] **Step 1: Write the failing tests**
  - `TestCheckWebhook`: accepts `https://discord.com/api/webhooks/<number>/<text>` when the test server answers 200. Refuses other hosts, `http`, and answers other than 200.
  - `TestWebhookNeverLeaks`: with a server that closes the connection, a 404 and a wrong address, the error contains no part of the webhook. In `up`, neither the output nor any argument contains it.
  - `TestAlertSettings`: with and without a webhook the YAML is valid, every route names an existing receiver, and only the first has `discord_configs`.
  - `TestUpExpiredToken`, `TestUpTokenOfOtherAccount`, `TestUpOffline`, `TestUpAsksForWebhookOnce`, `TestUpSkipsDiscord`: one for each row above.
  - `TestRetryIfFailed`: patches `{"operation":{"sync":{}}}` for `Failed` and `Error`, and does nothing for `Running` and `Succeeded`.
  - `TestInstallServicesWaitsForEveryService`: with two files and one application it keeps waiting. The timeout error names the missing one.
- [ ] **Step 2:** Run `go test ./internal/...`. Expected: the new tests FAIL.
- [ ] **Step 3: Implement.** Create the Secret before the monitoring application, because Alertmanager cannot start without it. Turn `alertmanager.enabled` on. `defaultRules` stays off. The service list uses chart `v0.2.0`.
- [ ] **Step 4:** Run `go test ./internal/...`. Expected: PASS.
- [ ] **Step 5:** Commit: `Send alerts to Discord and check the stored token`

### Task 5: `launchpad new`

**Files:** Create `internal/service/new.go`, `new_test.go`, `internal/cli/new.go`, `new_test.go`. Modify `internal/cli/root.go`.

**Interfaces:**
- Consumes: Tasks 1, 2 and 4
- Produces:

```go
type Manager struct {
	GitHub   github.Client
	Platform platform.Platform
	Get      func(ctx context.Context, name string) (version string, err error) // asks the service itself
	Say      func(string)
}
func (m Manager) New(ctx context.Context, name string) error
```

| Step | Already done when | Otherwise |
|---|---|---|
| Check | | Name, tools, sign-in, cluster answers, stored token works |
| Repository | It exists, is ours and is not archived | Create it |
| Code | `deploy/values.yaml` exists on `main` | Commit the rendered template, with the workflow set to the commit of the tag `v0.2.0` (`CommitOf`) |
| First build | `image.tag` is not empty | Wait up to 15 minutes. If the last build failed, start it again first |
| Register | `services/<name>.yaml` exists and names this repository | Write it |
| Live | | Refresh the list, wait for the application, then until the service answers with that version |

- A repository that exists and is not ours is refused, with a request to choose another name. An archived one is refused with "archived services keep their name".
- The question comes before the first change: `This creates the PUBLIC repository <owner>/<name>. Continue? [y/N]`. It is not asked again when continuing.
- A failed build prints its link and says to run the same command again.
- The end prints the address, the repository and `git clone` with its address.
- `--template` accepts only `python`, which is the default.

- [ ] **Step 1: Write a stand-in for GitHub and the cluster** in `new_test.go`: a `run.Fake` reply function with state (repositories, files, builds, applications). It can fail at call number *n*, either before or **after** the change took effect.
- [ ] **Step 2: Write the failing tests**
  - `TestNew`: one repository, one template commit, one entry, and the steps in the order above.
  - `TestNewRecoversFromEveryFailure`: for every *n* and both kinds of failure, the first run fails or succeeds, and a second run succeeds. Afterwards there is exactly one repository, one template commit and one entry.
  - `TestNewRefusesOtherRepository`, `TestNewRefusesArchived`, `TestNewRefusesEntryOfOtherRepository`: an error, and no call that writes.
  - `TestNewFailedBuild`: the error contains the build's link. The second run retries that build once.
  - `TestNewNeedsCluster`, `TestNewNeedsWorkingToken`: refused before anything is created.
  - `TestNewAsks`: `n`, Enter and no input create nothing. `--yes` does not ask.
- [ ] **Step 3:** Run `go test ./internal/service ./internal/cli`. Expected: FAIL, undefined names.
- [ ] **Step 4: Implement.**
- [ ] **Step 5:** Run the same command. Expected: PASS.
- [ ] **Step 6:** Commit: `Add launchpad new`

### Task 6: `launchpad status`

**Files:** Create `internal/service/status.go`, `status_test.go`, `internal/cli/status.go`, `status_test.go`

**Interfaces:**
- Produces:

```go
type Status struct {
	Name, Running, Wanted string // full versions, "" when none
	Healthy               bool
	Problem               string // why Wanted is not running, in plain words
}
func (m Manager) Status(ctx context.Context, name string) ([]Status, error) // "" means every service
```

```text
demo-shop      running 8a42d06   healthy
payments-api   running a1b2c3d   healthy
               waiting for e4f5a6b: it keeps crashing after it starts
```

`Running` is the version of the pods that are ready. `Wanted` is the version in Git. Problems come from the pods, in this order: the image cannot be downloaded, the program keeps crashing, the health check fails, still starting.

- [ ] **Step 1: Write the failing tests**
  - `TestStatus`: healthy; updating; new version crashing while the old one serves; nothing running.
  - `TestStatusExpiredToken`: `ImagePullBackOff` and a stored token that GitHub refuses give "the GitHub token has expired. Run launchpad up --new-token". When the token works, the message is that the image is missing.
  - `TestStatusClusterOff`: says that the cluster is not running and to run `launchpad up`, within 10 seconds.
  - `TestStatusUnknownName`, `TestStatusNoServices`: name the next command to use.
  - `TestStatusNeverPrintsToken`.
- [ ] **Step 2:** Run `go test ./internal/service ./internal/cli`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4:** Run the same command. Expected: PASS.
- [ ] **Step 5:** Commit: `Add launchpad status`

### Task 7: `launchpad rollback`

**Files:** Create `internal/service/rollback.go`, `rollback_test.go`, `internal/cli/rollback.go`, `rollback_test.go`

**Interfaces:**
- Consumes: `Client.Versions`, `Client.WriteFile`, `Manager.Status`
- Produces:

```go
func Previous(versions []string) (string, bool) // oldest first
func (m Manager) Rollback(ctx context.Context, name string) (from, to string, err error)
```

Which version:

1. If Git names a version that is not running, and an older one is, go back to the one that runs.
2. Otherwise use `Previous`. Read the versions from the oldest and keep a list. A new version is added at the end. A version that is already in the list was rolled back to, so everything after it is dropped as rejected. The answer is the last but one.

```text
A B        -> A        B is rolled back
A B A      -> none     B was rejected, nothing comes before A
A B A C    -> A        never B
A A B      -> A        repeats count once
```

**Difference from the design:** it says "the last version that completed a rollout". Ordinary deployments keep no lasting record of that, so a version that was replaced before it ever worked could be chosen. Running `rollback` again then moves further back. Stage 3 brings Argo Rollouts, which records it.

- [ ] **Step 1: Write the failing tests**
  - `TestPrevious`: the four rows above, plus an empty list and a single version.
  - `TestRollback`: only the tag line of `deploy/values.yaml` changes, comments stay, and the message is `Roll back to <7 characters>`. Then the application is refreshed, and the command waits until the old version runs.
  - `TestRollbackAfterStuckRelease`: the history is A, B, C, and neither B nor C ever started, so A still runs. It writes A, although `Previous` says B.
  - `TestRollbackNothingEarlier`: says so and writes nothing.
  - `TestRollbackDuringRelease`: `WriteFile` returns `ErrConflict` and Git now names another version. It stops with "a new release arrived, nothing was changed".
  - `TestRollbackNeedsCluster`: refused, because without it nobody knows what runs.
- [ ] **Step 2:** Run `go test ./internal/service ./internal/cli`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4:** Run the same command. Expected: PASS.
- [ ] **Step 5:** Commit: `Add launchpad rollback`

### Task 8: `launchpad delete`

**Files:** Create `internal/service/delete.go`, `delete_test.go`, `internal/cli/delete.go`, `delete_test.go`

**Interfaces:**
- Produces: `func (m Manager) Delete(ctx context.Context, name string) error`

Order: remove `services/<name>.yaml`, refresh the list, wait until the application is gone, archive the repository. Each step is skipped when already done. Without a running cluster it skips the wait and says that the service stops for good at the next `up`.

It works on a service that has an entry, or on a repository that is ours, which covers a half-finished `new`. Anything else is refused.

The question: `This stops <name> and archives <owner>/<name>. The code stays, and the name stays taken. Continue? [y/N]`

- [ ] **Step 1: Write the failing tests**
  - `TestDelete`: the order above, and no call that deletes a repository.
  - `TestDeleteRecoversFromEveryFailure`: as for `new`, using the same stand-in.
  - `TestDeleteHalfFinishedNew`, `TestDeleteRefusesOtherRepository`, `TestDeleteClusterOff`, `TestDeleteAsks`.
- [ ] **Step 2:** Run `go test ./internal/service ./internal/cli`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4:** Run `go test ./...`. Expected: PASS.
- [ ] **Step 5:** Commit: `Add launchpad delete`

### Task 9: Publish v0.2.0 and try it for real

**Files:** Modify `internal/cli/root.go` (0.2.0), `e2e/e2e_test.go`. In `demo-shop`: `.github/workflows/deploy.yml`, `Dockerfile`, `requirements.txt`, `.github/dependabot.yml`.

- [ ] **Step 1: Ask the owner** for a yes to: pushing the branch and tag `v0.2.0`, a pull request in `demo-shop` that moves it to `v0.2.0`, and a public test repository `launchpad-test-1` that ends up archived. Add `TestVersionsAgree`: the command's version, the chart's version and the chart reference in `services.yaml` are the same.
- [ ] **Step 2:** Push, tag, and wait for GitHub's tests. Expected: PASS.
- [ ] **Step 3:** The owner runs `launchpad up` and types the webhook, or presses Enter. Expected: `demo-shop` keeps running, and Prometheus lists both of its alerts.
For steps 5 and 6 the fault must depend on `APP_VERSION` not being `dev`. Otherwise the service's own tests stop the release on GitHub, as they should, and it never reaches the cluster.

- [ ] **Step 4:** Run `launchpad new launchpad-test-1`, press Ctrl+C during the first build, and run it again. Expected: it continues, the service answers, and there is one repository.
- [ ] **Step 5:** In `launchpad-test-1`, merge a version that crashes at its start. Expected: the old version keeps answering, `status` says that the new one keeps crashing, and `rollback` returns Git to the running version.
- [ ] **Step 6:** There too, merge a version whose `/` answers 500, and send traffic. Expected: `ServiceFailing` reaches Discord. Then `rollback` restores the service, and Discord reports the end.
- [ ] **Step 7:** Run `launchpad delete launchpad-test-1`. Expected: the address no longer answers, the repository is archived, `demo-shop` is untouched, and `new launchpad-test-1` is refused.
- [ ] **Step 8:** Merge the `demo-shop` pull request. Run `go test -tags e2e ./e2e`. Expected: PASS.
- [ ] **Step 9:** Commit: `Release 0.2.0`

### Task 10: Measure and document

**Files:** Modify `README.md`

- [ ] **Step 1:** Time `launchpad new` three times, from the command to the first answer. Task 9 gives none of these, because it was interrupted. Ask the owner first, because each run leaves an archived public repository (`launchpad-test-2` to `-4`), which only the owner can delete on GitHub's website.
- [ ] **Step 2:** Time `rollback` three times on one of them, from the command to the first answer from the old version, with steady traffic. Count failed requests.
- [ ] **Step 3:** Read the memory five times, a minute apart, as in stage 1. Expected: 6 GB or less.
- [ ] **Step 4:** Write `docs/by-hand.md`, a checklist for the same setup without Launchpad. The owner follows it once, timed. If the owner prefers not to, the README makes no comparison.
- [ ] **Step 5:** Update the README: the four commands, Discord, results with their method, the stage table, and the diagram from top to bottom so that GitHub's buttons do not cover it.
- [ ] **Step 6:** Run every test. Commit: `Document stage 2`. Ask before pushing.

## Needed from the owner

| When | What |
|---|---|
| Task 9 | Yes to pushing `v0.2.0`, the `demo-shop` change and one public test repository |
| Task 9 | A Discord webhook, typed into `launchpad up`, or Enter to go without |
| Task 10 | Yes to three more test repositories, and 30 to 60 minutes for the timing by hand (optional) |
| At the end | Yes to merging into `main` |

## Not in this stage

Gradual rollouts, automatic rollback, the Discord message about a rollback, rollout progress on the dashboard, and the demo's fault setting come in stage 3.
