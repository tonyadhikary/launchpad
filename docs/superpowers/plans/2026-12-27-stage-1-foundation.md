# Stage 1: Foundation Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `launchpad up` builds a local cluster from nothing, a merge to `demo-shop` goes live by itself, and Grafana shows its traffic.

**Architecture:** A Go command drives `k3d`, `helm`, `kubectl` and `gh`. It installs Argo CD, which then installs monitoring and every service listed in the `launchpad-state` repository. Services share one Helm chart and one reusable GitHub Actions workflow, both kept in the `launchpad` repository.

**Tech Stack:** Go, Cobra, k3d, Argo CD, Helm, Prometheus, Grafana, GitHub Actions, Trivy, Python, FastAPI.

**Spec:** `docs/superpowers/specs/2026-12-27-launchpad-design.md`

## Global Constraints

- Windows 11, Docker Desktop. Whole cluster uses 6 GB or less.
- Everything listens only on `127.0.0.1`. Web port is **8080**, because Windows' own web server (IIS) holds port 80.
- Every `kubectl` and `helm` call names the context `k3d-launchpad`, so no other cluster can be touched.
- Secrets never appear in Git, logs, error messages or command arguments. They reach `kubectl` through standard input.
- Git commits and pull requests carry no AI attribution lines.
- Creating or pushing to a GitHub repository, and installing software, need the owner's yes first.
- Commit after each task. Use the existing Git identity.

Pinned versions:

| Item | Version |
|---|---|
| k3s image | `rancher/k3s:v1.37.4-k3s1` |
| k3d / Helm / GitHub CLI | 5.9.0 / 4.3.3 / 2.108.0 |
| Argo CD chart | `argo-cd` 10.20.14 (app 3.6.7) from `https://argoproj.github.io/argo-helm` |
| Monitoring chart | `kube-prometheus-stack` 96.11.0 from `https://prometheus-community.github.io/helm-charts` |
| Trivy | 0.77.0 |
| Python packages | fastapi 0.168.5, uvicorn 0.58.0, prometheus-client 0.27.0, httpx 0.29.0, pytest 9.2.0, ruff 0.17.8 |

GitHub Actions, pinned by commit with the version in a comment:

| Action | Commit |
|---|---|
| actions/checkout v7.0.1 | `3d3c42e5aac5ba805825da76410c181273ba90b1` |
| actions/setup-go v7.1.0 | `d8cbb8045d7f43706b9177cceb36c1f91a6644d5` |
| actions/setup-python v7.1.0 | `6d4fd22b20465ccc0f7354476588e8df7c9ca0e0` |
| docker/setup-buildx-action v4.4.1 | `f87e5991a6d7451dcb8d9637bfbc97413f497069` |
| docker/login-action v4.8.0 | `8aa5831fb8d48d8f76594c7ddde61ae58019f550` |
| docker/build-push-action v7.4.0 | `c3c9e263c25d99ce0380d002d59b67737d91b0dc` |
| aquasecurity/trivy-action v0.36.0 | `ed142fd0673e97e23eac54620cfb913e5ce36c25` |

## Review Focus

1. Docker's app is open but its engine is stuck, so Docker commands hang: stop within 10 seconds and say so. (Task 2)
2. The laptop restarted and the cluster exists but is stopped: `up` starts it instead of failing or rebuilding. (Task 2)
3. `up` was interrupted during a Helm install: running it again recovers. (Task 4)
4. The pasted token is wrong, expired, or can do more than read packages: refuse it and explain, before storing it. (Task 3)
5. Port 8080 is taken by another program: say so before creating anything. (Task 2)

## Files

```text
launchpad/
  main.go                          starts the command
  internal/run/run.go              runs other programs, with a fake for tests
  internal/cli/{root,up,down}.go   commands and what they print
  internal/cluster/cluster.go      prerequisites and the k3d cluster
  internal/cluster/k3d.yaml        cluster settings
  internal/github/token.go         checks the package-reading token
  internal/platform/platform.go    installs everything inside the cluster
  internal/platform/manifests/     Argo CD values, monitoring, dashboard, service list
  chart/                           Helm chart shared by all services
  .github/workflows/ci.yml         checks this repository
  .github/workflows/service.yml    reusable workflow that services call
  e2e/e2e_test.go                  checks a real cluster
demo-shop/                         separate repository
launchpad-state/                   separate repository
```

---

### Task 1: Command skeleton and program runner

**Files:** Create `go.mod` (module `github.com/tonyadhikary/launchpad`), `main.go`, `internal/run/run.go`, `internal/cli/root.go`, `.gitignore`, `.gitattributes`, `LICENSE` (MIT), `README.md`, `.github/workflows/ci.yml`. Test `internal/run/run_test.go`.

**Interfaces, produced:**

```go
package run

type Cmd struct {
    Name    string
    Args    []string
    Stdin   string        // never printed or included in errors
    Timeout time.Duration // 0 means 2 minutes
}
type Runner interface { Run(ctx context.Context, c Cmd) (stdout string, err error) }
type Exec struct{}
type Fake struct { Calls []Cmd; Reply func(Cmd) (string, error) }
var ErrTimeout, ErrNotFound error // for errors.Is

package cli
func NewRoot(r run.Runner, in io.Reader, out io.Writer) *cobra.Command
```

- [ ] **Step 1:** Run `git init -b main`, then commit the two existing documents as `Add design and stage 1 plan`.
- [ ] **Step 2: Write failing tests** for `Exec`. Re-run the test binary as the child process, so they work on Windows and Linux.

| Test | Asserts |
|---|---|
| `TestExecReturnsStdout` | returned text equals what the child wrote |
| `TestExecErrorIncludesStderrNotStdin` | with stdin `s3cret`, the error contains the child's stderr and not `s3cret` |
| `TestExecTimeout` | a 10 s child with a 200 ms timeout returns within 2 s and `errors.Is(err, ErrTimeout)` |
| `TestExecMissingProgram` | `errors.Is(err, ErrNotFound)` |

- [ ] **Step 3:** Run `go test ./internal/run`. Expected: does not compile.
- [ ] **Step 4:** Implement `run.go`. Set `exec.Cmd.WaitDelay` to 1 s so a grandchild holding the output cannot block a timeout. `root.go` provides `launchpad --version` and help.
- [ ] **Step 5:** Run `go test ./...`. Expected: PASS.
- [ ] **Step 6:** `ci.yml` runs on push and pull request with `permissions: contents: read`: `gofmt -l .` must print nothing, then `go vet ./...`, `go test ./...`.
- [ ] **Step 7:** Commit `Add command skeleton`.

---

### Task 2: Create, start and delete the cluster

**Files:** Create `internal/cluster/cluster.go`, `internal/cluster/k3d.yaml`, `internal/cli/down.go`. Test `internal/cluster/cluster_test.go`, `internal/cli/down_test.go`.

**Interfaces, consumed:** `run.Runner`, `run.Cmd`, `run.Fake`.

**Interfaces, produced:**

```go
package cluster
const Name = "launchpad"
const Context = "k3d-launchpad"
const WebPort = 8080
type State int // Missing, Stopped, Running
func CheckTools(ctx context.Context, r run.Runner) error
func CheckPort(port int) error
func GetState(ctx context.Context, r run.Runner) (State, error)
func Ensure(ctx context.Context, r run.Runner) error
func Delete(ctx context.Context, r run.Runner) error
```

- [ ] **Step 1: Write failing tests.**

| Test | Asserts |
|---|---|
| `TestCheckToolsNamesEveryMissingTool` | with `k3d` and `helm` missing, one error names both and gives `winget install -e --id k3d.k3d` and `winget install -e --id Helm.Helm` |
| `TestCheckToolsDockerStuck` | `docker version` returning `ErrTimeout` gives an error containing `Docker is open but its engine is not responding`; the call's timeout is 10 s |
| `TestCheckToolsNotSignedIn` | failing `gh auth status` gives an error containing `gh auth login` |
| `TestCheckPortTaken` | with a listener on a free port, the error contains that port number |
| `TestEnsureMissing` | checks the port, then runs `k3d cluster create --config -` with `k3d.yaml` on stdin |
| `TestEnsureStopped` | runs `k3d cluster start launchpad` and never `create` |
| `TestEnsureRunning` | changes nothing, and does not check the port |
| `TestDownAsksFirst` | answering `n` runs no delete; `--yes` skips the question |
| `TestDownNoCluster` | prints `Nothing to delete` and succeeds |

- [ ] **Step 2:** Run `go test ./internal/cluster ./internal/cli`. Expected: does not compile.
- [ ] **Step 3:** Implement. `GetState` reads `k3d cluster list -o json` and compares `serversRunning` with `serversCount`. `k3d.yaml`:

```yaml
apiVersion: k3d.io/v1alpha5
kind: Simple
metadata:
  name: launchpad
servers: 1
agents: 0
image: rancher/k3s:v1.37.4-k3s1
kubeAPI:
  hostIP: "127.0.0.1"
  hostPort: "6550"
ports:
  - port: 127.0.0.1:8080:80
    nodeFilters: [loadbalancer]
```

- [ ] **Step 4:** Run the tests. Expected: PASS.
- [ ] **Step 5: Real check** (needs k3d installed). Call `Ensure` through a temporary `up` command. Run `kubectl --context k3d-launchpad get nodes`: one node `Ready`. Run `k3d cluster stop launchpad`, then `up`: it starts again. Run `launchpad down --yes`: `k3d cluster list` is empty.
- [ ] **Step 6:** Commit `Create and delete the local cluster`.

---

### Task 3: Check and store the package-reading token

**Files:** Create `internal/github/token.go`, `internal/platform/platform.go`. Test `internal/github/token_test.go`, `internal/platform/secret_test.go`.

**Interfaces, produced:**

```go
package github
// Check asks baseURL + "/user" who owns the token. The real baseURL is https://api.github.com.
func Check(ctx context.Context, baseURL, token string) (login string, err error)

package platform
type Platform struct { Run run.Runner; Owner string }
func (p Platform) HasPackageToken(ctx context.Context) (bool, error)
func (p Platform) StorePackageToken(ctx context.Context, login, token string) error
```

- [ ] **Step 1: Write failing tests** using `httptest`.

| Test | Asserts |
|---|---|
| `TestCheckAcceptsReadPackages` | header `X-OAuth-Scopes: read:packages` returns the login |
| `TestCheckRejectsExtraScopes` | `read:packages, repo` is refused; the error contains `repo` and `can do more than read packages` |
| `TestCheckRejectsMissingScope` | no scopes header is refused; the error says to create a **classic** token with only `read:packages` |
| `TestCheckExpired` | status 401 gives an error containing `wrong or expired` |
| `TestCheckNeverLeaksToken` | no error from any case above contains the token |
| `TestStoreUsesStdin` | the token is in no `Args`; `Stdin` holds a `kubernetes.io/dockerconfigjson` Secret named `ghcr` in namespace `services` for `ghcr.io` |

- [ ] **Step 2:** Run `go test ./internal/github ./internal/platform`. Expected: does not compile.
- [ ] **Step 3:** Implement. Store with `kubectl --context k3d-launchpad apply -f -`, sending the namespace and the Secret together. Add `--server-side`, so that the token is not copied into the last-applied annotation.
- [ ] **Step 4:** Run the tests. Expected: PASS.
- [ ] **Step 5:** Commit `Check and store the package token`.

---

### Task 4: Install Argo CD and monitoring

**Files:** Modify `internal/platform/platform.go`. Create `internal/platform/manifests/argocd-values.yaml`, `monitoring.yaml`, `dashboard.json`. Test `internal/platform/platform_test.go`.

**Interfaces, produced:**

```go
func (p Platform) InstallArgoCD(ctx context.Context) error
func (p Platform) InstallMonitoring(ctx context.Context) error
func (p Platform) WaitForApp(ctx context.Context, name string, timeout time.Duration) error // Synced and Healthy
```

Fixed values:

- **Argo CD:** namespace `argocd`; `server.insecure: true`; address `argocd.localhost`; `timeout.reconciliation: 60s`; `timeout.reconciliation.jitter: 0s`; Dex and notifications off.
- **Monitoring:** an Argo CD Application named `monitoring`, namespace `monitoring`, with `ServerSideApply=true` and `CreateNamespace=true`. Data is kept for 2 days. Alertmanager is off until stage 2. `kubeControllerManager`, `kubeScheduler`, `kubeProxy` and `kubeEtcd` are off because k3s does not expose them. `serviceMonitorSelectorNilUsesHelmValues` and `ruleSelectorNilUsesHelmValues` are `false`.
- **Grafana:** address `grafana.localhost`. Viewing needs no login, which is acceptable because it is reachable only from this computer. The admin password is 32 random characters in a Secret named `grafana-admin`, created only if missing. The chart must use this Secret: its own random password would change on every sync.
- **Dashboard:** a ConfigMap labelled `grafana_dashboard: "1"`, unique ID `launchpad-services`, with a `service` picker. Panels: requests per second, failure percentage (status 5xx), 95th percentile response time, running version.

- [ ] **Step 1: Write failing tests.**

| Test | Asserts |
|---|---|
| `TestInstallArgoCDArgs` | runs `helm upgrade --install argocd` with version `10.20.14`, `--kube-context k3d-launchpad`, and a timeout of 10 minutes |
| `TestInstallArgoCDRecovers` | when `helm status` reports `pending-install`, it uninstalls `argocd` first, then installs |
| `TestEveryCallNamesContext` | every recorded `kubectl` and `helm` call names `k3d-launchpad` |
| `TestGrafanaPasswordKept` | when the Secret exists, no new one is applied |
| `TestWaitForAppTimeout` | the error names the app and includes Argo CD's last health message |
| `TestDashboardIsValid` | `dashboard.json` parses and has the four panels and the `service` picker |

- [ ] **Step 2:** Run the tests. Expected: FAIL.
- [ ] **Step 3:** Implement, with manifests embedded through `embed`.
- [ ] **Step 4:** Run `go test ./...`. Expected: PASS.
- [ ] **Step 5: Real check.** On a fresh cluster, `http://grafana.localhost:8080` opens the dashboard without a login, and `http://argocd.localhost:8080` shows `monitoring` as Healthy.
- [ ] **Step 6:** Commit `Install Argo CD and monitoring`.

---

### Task 5: Shared service chart

**Files:** Create `chart/Chart.yaml`, `chart/values.yaml`, `chart/values.schema.json`, `chart/templates/{deployment,service,ingress,servicemonitor}.yaml`. Test `chart/chart_test.go`. Modify `ci.yml`.

**Interfaces, produced:** the settings a service may put in `deploy/values.yaml`:

```yaml
name: demo-shop            # required: 3-40 lowercase letters, digits, hyphens
image:
  repository: ghcr.io/tonyadhikary/demo-shop   # required
  tag: ""                                      # required: full commit ID, written by CI
port: 8000
replicas: 2
probePaths: ["/"]          # used in stage 3
resources:
  requests: { cpu: 50m, memory: 64Mi }
  limits: { cpu: 500m, memory: 256Mi }
```

- [ ] **Step 1: Write failing tests** that run `helm template` and parse the output.

| Test | Asserts |
|---|---|
| `TestRunsAsNonRoot` | `runAsNonRoot: true`, `allowPrivilegeEscalation: false`, all capabilities dropped, read-only root filesystem |
| `TestLimitsPresent` | processor and memory limits match the defaults above |
| `TestHealthChecks` | readiness and liveness use `/healthz` on the service's port |
| `TestIngressHost` | host is `demo-shop.localhost`, class `traefik` |
| `TestMonitored` | a ServiceMonitor scrapes `/metrics` every 15 s |
| `TestVersionPassed` | environment variable `APP_VERSION` equals `image.tag` |
| `TestPullSecret` | `imagePullSecrets` names `ghcr` |
| `TestRejectsBadValues` | empty `image.tag`, and name `Bad_Name`, both make `helm template` fail |

- [ ] **Step 2:** Run `go test ./chart`. Expected: FAIL.
- [ ] **Step 3:** Write the chart. Mount an empty `/tmp`, because the root filesystem is read-only.
- [ ] **Step 4:** Run `go test ./chart` and `helm lint chart` with the example values above and tag `abc`. Expected: PASS, 0 failures. Add both to `ci.yml`.
- [ ] **Step 5:** Commit `Add shared service chart`.

---

### Task 6: Demo service

**Files, in `demo-shop`:** Create `app/main.py`, `app/metrics.py`, `tests/test_app.py`, `requirements.txt`, `requirements-dev.txt`, `Dockerfile`, `.dockerignore`, `.gitignore`, `README.md`, `deploy/values.yaml` (the example from Task 5).

**Interfaces, produced:** `GET /` returns `{"service": "demo-shop", "version": "<APP_VERSION>"}`; `GET /products` returns three fixed products; `GET /healthz` returns `{"status": "ok"}`; `GET /metrics` exposes `http_requests_total{method,path,status}`, `http_request_duration_seconds{method,path}` and `app_info{version}`.

- [ ] **Step 1: Write failing tests.**

| Test | Asserts |
|---|---|
| `test_home_shows_version` | with `APP_VERSION=abc123`, the version is `abc123` |
| `test_products` | status 200 and three items, each with `id`, `name` and `price` |
| `test_requests_are_counted` | two calls to `/products` raise its counter by 2 |
| `test_unknown_paths_share_one_label` | `/x1` and `/x2` are both counted under path `unmatched`, so random addresses cannot flood Prometheus |
| `test_crash_counts_as_500` | a route that raises is counted with status `500` |
| `test_health_and_metrics_not_counted` | calls to `/healthz` and `/metrics` add nothing |

- [ ] **Step 2:** Run `python -m pytest`. Expected: FAIL.
- [ ] **Step 3:** Implement. Metrics are middleware in `metrics.py`, so stage 2 can move the file into the template unchanged. The Dockerfile starts from `python:3.13-slim`, runs as user ID 10001 and listens on 8000 with one worker.
- [ ] **Step 4:** Run `python -m pytest` and `ruff check .`. Expected: PASS.
- [ ] **Step 5: Real check.** Run the image with `--read-only --tmpfs /tmp -p 127.0.0.1:8000:8000`. `/healthz` returns 200 and `docker exec <id> id -u` prints `10001`. Remove the container.
- [ ] **Step 6:** Run `git init -b main` and commit `Add demo shop`.

---

### Task 7: Reusable workflow and the three repositories

**Files:** Create `launchpad/.github/workflows/service.yml`, `demo-shop/.github/workflows/deploy.yml`, `launchpad-state/services/demo-shop.yaml`, `launchpad-state/README.md`.

**Interfaces, produced:** `service.yml` is called with `workflow_call` and no inputs. State file format:

```yaml
name: demo-shop
repo: https://github.com/tonyadhikary/demo-shop.git
```

- [ ] **Step 1:** Write `service.yml` with two jobs.
  - `build`: runs `ruff check .` and `pytest`; builds the image and loads it locally; scans it with Trivy (`severity: CRITICAL`, `ignore-unfixed: true`, `exit-code: 1`); then, on `main` only, pushes `ghcr.io/<owner>/<repo>:<full commit ID>` with the label `org.opencontainers.image.source`. The scanned image is the one pushed, not a second build.
  - `release`: on `main` only, after `build`. It sets `.image.tag` in `deploy/values.yaml` with `yq` and pushes the commit `Deploy <short ID>`. If the push is refused, it pulls with rebase and tries again, up to three times.
- [ ] **Step 2:** Write `deploy.yml`: runs on pull requests, and on pushes to `main` with `paths-ignore: [deploy/**]`; calls `tonyadhikary/launchpad/.github/workflows/service.yml@v0.1.0`; grants only `contents: write` and `packages: write`; concurrency group `release-${{ github.ref }}` with `cancel-in-progress: false`.
- [ ] **Step 3:** Run `docker run --rm -v "${PWD}:/repo" -w /repo rhysd/actionlint:latest` in both repositories. Expected: no output.
- [ ] **Step 4: Ask the owner** to approve creating three **public** repositories: `launchpad`, `launchpad-state`, `demo-shop`. Wait for the yes.
- [ ] **Step 5:** Create and push them with `gh repo create <name> --public --source . --push`. Push `launchpad` and its tag `v0.1.0` first, because the others refer to it.
- [ ] **Step 6: Real check.** The `demo-shop` run succeeds, a `Deploy` commit appears with the full commit ID, and that commit starts no second run.
- [ ] **Step 7: Scan check.** On a branch, set the base image to `python:3.8-slim-buster` and open a pull request. Expected: the scan stops it and nothing is pushed. Close the pull request. If the scan finds nothing critical, choose another outdated image; do not weaken the rule.

---

### Task 8: The whole `up` command

**Files:** Create `internal/cli/up.go`, `internal/platform/manifests/services.yaml`, `e2e/e2e_test.go`. Modify `platform.go`, `README.md`. Test `internal/cli/up_test.go`.

**Interfaces, consumed:** everything produced by Tasks 2 to 4.

**Interfaces, produced:** `func (p Platform) InstallServices(ctx context.Context) error`, and `launchpad up [--new-token]`.

`services.yaml` is an Argo CD ApplicationSet. It reads `services/*.yaml` from `launchpad-state` every 30 seconds and creates one Application per file, in namespace `services`. Each has two sources: `chart/` from `launchpad` at tag `v0.1.0`, and the service's repository as `$values`, using `$values/deploy/values.yaml`. Sync is automatic, with pruning and self-heal on. The owner's GitHub name comes from `gh api user --jq .login`.

- [ ] **Step 1: Write failing tests.**

| Test | Asserts |
|---|---|
| `TestUpOrder` | tools, cluster, token, Argo CD, monitoring, services, in that order |
| `TestUpFailureSaysWhatNext` | if monitoring fails, the output names that step, the reason, and `Run launchpad up again to continue`; later steps do not run |
| `TestUpAsksForTokenOnce` | no question if the token is stored; `--new-token` asks again |
| `TestUpNeedsTerminalForToken` | without a terminal and without a stored token, it fails with a clear message instead of waiting forever |
| `TestUpNeverPrintsToken` | the output does not contain the typed token |
| `TestServicesManifestUsesOwner` | owner `someone` gives addresses under `github.com/someone/` |

- [ ] **Step 2:** Run the tests. Expected: FAIL.
- [ ] **Step 3:** Implement. Read the token with `golang.org/x/term`, so typing stays hidden. On success, print the Grafana and Argo CD addresses, and the command that reveals the Argo CD password, but not the password.
- [ ] **Step 4:** Run `go test ./...`. Expected: PASS.
- [ ] **Step 5: Write `e2e_test.go`** with build tag `e2e`. It connects to `127.0.0.1:8080` and sets the `Host` header, because Windows may not resolve `.localhost` outside a browser.

| Test | Asserts |
|---|---|
| `TestDemoShopResponds` | `/` returns 200, with the version in `demo-shop`'s `deploy/values.yaml` |
| `TestTrafficReachesPrometheus` | after 50 requests to `/products`, the counter for `demo-shop` rises by at least 50 within 60 s |
| `TestDashboardExists` | Grafana returns the dashboard `launchpad-services` |

- [ ] **Step 6: The owner runs** `launchpad down`, then `launchpad up`, in their own terminal, and types the token. Then run `go test -tags e2e ./e2e`. Expected: PASS.
- [ ] **Step 7:** Run `up` again. Expected: it finishes without a question, and no pod restarts.
- [ ] **Step 8:** Commit `Complete the up command`.

---

### Task 9: Prove it and write it down

**Files:** Modify `README.md`. Create `docs/images/stage-1-dashboard.png`.

- [ ] **Step 1: Merge test.** Change a product name in `demo-shop` through a pull request and merge it, with the owner's yes. Touch nothing else. `http://demo-shop.localhost:8080/products` shows the new name. Record the time from merge to live.
- [ ] **Step 2: Bad build test.** Open a pull request with a failing test. Expected: nothing is deployed. Close it.
- [ ] **Step 3: Memory.** Read `docker stats --no-stream` five times, one minute apart, while idle. If the highest total is over 6 GB, reduce Prometheus retention and requests before continuing.
- [ ] **Step 4: README.** What it does, a diagram, how to run it, addresses, how to create the token, how to remove everything, and the measured numbers with their method. State that stages 2 and 3 are not built yet.
- [ ] **Step 5:** Commit `Document stage 1`, and push with the owner's yes.

## Needed from the owner

| When | What |
|---|---|
| Before Task 2 | Yes to installing k3d, Helm and GitHub CLI |
| Before Task 7 | Sign in with `gh auth login -s workflow`, and yes to three public repositories |
| Task 8 | Create a classic GitHub token with only `read:packages`, and type it into `launchpad up` |

## Not in this stage

`new`, `status`, `rollback`, `delete`, the template, alerts and Discord come in stage 2. Gradual rollouts, automatic rollback and the demo's fault setting come in stage 3.
