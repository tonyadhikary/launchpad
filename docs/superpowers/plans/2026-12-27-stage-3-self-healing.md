# Stage 3: Self-Healing Releases Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A failing, slow or crashing release is undone without a person, a healthy one is not, and Discord and `launchpad status` explain why.

**Architecture:** The shared chart replaces each service's Deployment with an Argo Rollouts `Rollout`. Traefik splits the traffic 10%, 50%, 100%, and Prometheus measures only the new version. A second check runs beside the steps and watches that the new version is up. Argo Rollouts sends its message to Alertmanager, which already holds the Discord address.

**Tech Stack:** As in stage 2, plus Argo Rollouts.

**Spec:** `docs/superpowers/specs/2026-12-27-launchpad-design.md`

## Global Constraints

- Windows 11, Docker Desktop. Whole cluster uses 6 GB or less, also during a rollout. Stage 2 measured 4.6 to 4.7 GB idle.
- Traffic to the new version: 10%, 50%, 100%. The first two steps last one minute each, with a check every 15 seconds.
- A check fails if more than 5% of requests fail, or if the slowest 5% take longer than 500 ms. A service can change both limits. Two failed checks undo the release.
- Missing measurements neither continue a release nor undo it. `status` reports them.
- A service's first release goes straight to 100%.
- Discord gets one message per undone release: the service, both versions, the failed check, its value and its limit.
- Everything listens only on `127.0.0.1`, web port 8080. Every `kubectl` and `helm` call names the context `k3d-launchpad`.
- The package token and the Discord webhook never appear in Git, logs, error messages or command arguments.
- Every failure says which step failed, why, and what to do next.
- Git commits and pull requests carry no AI attribution lines.
- Pushing, tagging, merging and creating repositories need the owner's yes first.
- Work on branch `stage-3-self-healing`. Commit after each task. Every test is seen failing before its code is written.

New pinned versions. Everything else stays as in the earlier plans.

| Item | Version |
|---|---|
| Argo Rollouts chart | 2.44.2 (Argo Rollouts v1.11.0) |
| Traffic image | `curlimages/curl:8.24.0@sha256:7e4453d5b75226300a567e6b7b865d8c0da503d1550bbf5cd57849d69c8d9d4c` |
| Launchpad release | `v0.3.0` |

## Checked before writing this plan

Tried in a throwaway cluster with the same k3s, Traefik and Argo CD, and shorter waiting times. The cluster is deleted.

| Question | Result |
|---|---|
| Does Argo CD undo the traffic split? | No, as long as the chart leaves `weight` out |
| Failing release | Undone, all traffic back on the old version |
| Going back to a recent version | 1 second with `rollbackWindow`, instead of repeating the steps. No failed requests |
| Setting Git to the running version after a rejection | Healthy at once |
| Prometheus stopped, or no traffic | The release waits at its step, and is judged when measurements return |
| Moving from Deployment to Rollout under traffic | 1 of 1,063 requests failed. With `PruneLast=true` 0 of 855 failed |
| Argo Rollouts' own memory | 74 to 94 MB |

Four things went wrong there, and shape this plan:

1. **Argo Rollouts' own time limit is not reliable.** After a rejected release, `progressDeadlineAbort` never fired for a following one that crashed, because a leftover `scale-down-deadline` note makes it wait forever. A background check, `running`, replaces it. It worked for two crashing releases in a row.
2. **0 failed of 0 requests is `NaN`, which counted as a failure.** Every query must return nothing when there is no traffic: `… / (sum(rate(…)) > 0)`.
3. **The message can only name the old version if a check looks it up.** A `web` check asks Prometheus for `app_info` of the old copies. Its answer arrives in quotation marks.
4. **`round` breaks the message when there is a percentage.** `printf "%.0f"` works.

Not yet tried, so the tasks below check them first: copy labels by role (Task 1), traffic as a repeating background job (Task 2), the exact Rollouts metric names (Task 3), and the label `step-index` on a run (Task 2). The message with a percentage was only rendered on its own, not sent by Rollouts.

## Review Focus

1. Two bad releases directly after each other, the second crashing at its start: both are undone. (Tasks 2 and 7)
2. The new version starts, then dies under its first requests. It then reports no numbers at all, which must not look like missing measurements: undone. (Tasks 2 and 7)
3. Only the settings in `deploy/values.yaml` change, so the old and new version have the same name: `status` says that the new settings were rejected, not that all is well. (Task 5)
4. `rollback` when an earlier release was rejected or replaced halfway: it skips that one. (Task 6)
5. `launchpad up` on a cluster from stage 2: services keep answering, and the owner does not type the webhook again. (Tasks 3, 4 and 7)

## Files

```text
chart/templates/rollout.yaml          replaces deployment.yaml
chart/templates/analysis.yaml         the checks: one per step, one beside all steps
chart/templates/service.yaml          adds the service for the new version
chart/templates/route.yaml            replaces ingress.yaml, splits the traffic
chart/templates/podmonitor.yaml       replaces servicemonitor.yaml
internal/platform/rollouts.go         installs Argo Rollouts
internal/platform/manifests/rollouts-values.yaml   settings and the message
internal/platform/alerts.go           sends the message to Discord once
internal/service/release.go           reads a release: step, result, reason
internal/service/{status,rollback}.go use it
```

---

### Task 1: The chart splits traffic

**Files:** Create `chart/templates/rollout.yaml`, `route.yaml`, `podmonitor.yaml`. Delete `deployment.yaml`, `ingress.yaml`, `servicemonitor.yaml`. Modify `service.yaml`, `values.yaml`, `values.schema.json`, `chart_test.go`.

**Interfaces:**
- Produces: `Rollout` `<name>`; services `<name>` (old version) and `<name>-canary` (new version); `TraefikService` and `IngressRoute` `<name>`; metrics labels `service=<name>`, `rollouts_pod_template_hash`, and `role` (`stable` or `canary`); settings:

```yaml
release:
  maxFailures: 0.05   # share of requests, above 0 and below 1
  maxSeconds: 0.5     # for the slowest 5%
  startSeconds: 60    # time a new version has to start
```

The pod itself stays as it is. Rollout settings: `rollbackWindow: {revisions: 3}`, `progressDeadlineSeconds: 600`, no `progressDeadlineAbort`, `analysis: {successfulRunHistoryLimit: 20, unsuccessfulRunHistoryLimit: 20}`, and `canaryMetadata`/`stableMetadata` that set the label `role`. Steps: `setWeight 10`, analysis, `setWeight 50`, analysis.

- [ ] **Step 1: Write the failing tests** in `chart_test.go`
  - `TestTrafficSteps`: weights are exactly 10 and 50, each followed by an analysis with the hash of the newest version.
  - `TestWeightIsLeftToRollouts`: neither entry of the `TraefikService` has `weight`.
  - `TestNoDeployment`: nothing renders as `Deployment`, `Ingress` or `ServiceMonitor`.
  - `TestCanaryServiceIsNotTheService`: `<name>-canary` does not carry `app.kubernetes.io/name: <name>`.
  - `TestEveryCopyIsCountedOnce`: one `PodMonitor`, every 5 seconds, which sets `service` to the name and copies both pod labels. A monitor per service would count each copy twice, because outside a release both services point to the same copies.
  - `TestReleaseSettings`: the defaults above. The schema refuses `maxFailures: 1`, `maxFailures: 0`, `maxSeconds: 0`, `startSeconds: 5` and an unknown key.
  - The existing tests about users, limits, probes and the pull secret now read the `Rollout`.
- [ ] **Step 2:** Run `go test ./chart`. Expected: FAIL.
- [ ] **Step 3:** Write the templates.
- [ ] **Step 4:** Run `go test ./chart` and `helm lint chart`. Expected: PASS.
- [ ] **Step 5:** Try it in a throwaway cluster `lpcheck` (API port 6551, web port 18080, `--kubeconfig-update-default=false`). Expected: after a release both roles appear as labels, and `role` changes to `stable` when the release completes. If `role` does not work, the alerts in Task 3 use the hash of the old version instead.
- [ ] **Step 6:** Commit: `Split traffic between the old and the new version`

### Task 2: The checks

**Files:** Create `chart/templates/analysis.yaml`, `chart/analysis_test.go`. Modify `chart/templates/rollout.yaml`, `chart/values.yaml`.

**Interfaces:**
- Consumes: the labels and settings of Task 1
- Produces: `AnalysisTemplate` `<name>` with the checks `failures` and `slowness`, and `<name>-running` with `running`, `old-version` and `traffic`. Tasks 4 to 6 use these names.

| Check | Asks | Fails when | Timing |
|---|---|---|---|
| `failures` | share of 5xx answers of the new version, last 30 s | above `maxFailures`, twice | every 15 s, 4 times, first after 15 s |
| `slowness` | `histogram_quantile(0.95, …)` of the new version, last 30 s | above `maxSeconds`, twice | the same |
| `running` | `kube_replicaset_status_ready_replicas` of `<name>-<hash>` | below 1, twice | first after `startSeconds`, then every 15 s until the release ends |
| `old-version` | `app_info` of the old version's hash | never (`dryRun`) | once, at the start |
| `traffic` | a job that requests every `probePaths` entry from `<name>-canary`, 5 times a second for 55 s | never (`dryRun`) | every 60 s until the release ends |

`failureLimit: 1` means that the second failure undoes the release. `consecutiveErrorLimit: 100000` makes missing measurements wait. Prometheus is at `http://monitoring-kube-prometheus-prometheus.monitoring:9090`. The traffic runs beside all steps, not inside one: otherwise it would stop after a minute, and a quiet service would never be judged once Prometheus came back. The job has no secrets, runs as a non-root user, and has limits of 50m processor time and 32 MB.

- [ ] **Step 1: Write the failing tests**
  - `TestChecksOnlyNewVersion`: every query contains the hash argument.
  - `TestNoTrafficIsNoResult`: Prometheus' own `promtool test rules`, with the queries as recording rules: 40 of 100 failed gives 0.4; no failed request gives 0; **no requests give no value, not `NaN`**. For `slowness`, answers of 0.8 s give more than 0.5, and no requests give no value.
  - `TestLimitsComeFromSettings`: changed settings appear in the conditions.
  - `TestMissingMeasurementsWait`: every Prometheus check has the high error limit.
  - `TestHelpersNeverJudge`: `traffic` and `old-version` are in `dryRun`, and `failures`, `slowness` and `running` are not.
  - `TestTrafficOnlyReads`: the job's command only sends GET requests, and a path with a quotation mark or `$(…)` stays one argument.
- [ ] **Step 2:** Run `go test ./chart`. Expected: FAIL.
- [ ] **Step 3:** Write the checks.
- [ ] **Step 4:** Run `go test ./chart`. Expected: PASS.
- [ ] **Step 5:** Try in the throwaway cluster, with monitoring installed and a small test app: healthy, failing, slow, crashing at the start, **crashing directly after a rejected release, and dying at the first request**. Expected: only the healthy one completes, and the other five are undone. A failed step's run carries `step-index` 1 or 3. Stop Prometheus during a release for a minute: it waits, then completes.
- [ ] **Step 6:** Commit: `Undo a release that fails, is slow or does not run`

### Task 3: Installation, alerts and dashboard

**Files:** Create `internal/platform/rollouts.go`, `rollouts_test.go`, `manifests/rollouts-values.yaml`. Modify `internal/cli/up.go`, `up_test.go`, `manifests/{monitoring,services}.yaml`, `manifests/dashboard.json`, `chart/templates/prometheusrule.yaml`, `chart/alerts_test.go`, `services_test.go`, `platform_test.go`.

**Interfaces:**
- Consumes: `Platform.helm`, the labels of Task 1
- Produces: `func (p Platform) InstallRollouts(ctx context.Context) error`

Order in `up`: Argo CD, monitoring, **Argo Rollouts**, services. The new chart needs Rollouts, so it must be ready before the services change. One copy of the controller, metrics on, dashboard off. `monitoring.yaml` gains `podMonitorSelectorNilUsesHelmValues: false`. The service list gains `PruneLast=true`.

- [ ] **Step 1:** Read the controller's `/metrics` in the throwaway cluster, and note the exact name for available copies (expected: `rollout_info_replicas_available`).
- [ ] **Step 2: Write the failing tests**
  - `TestInstallRollouts`: exact chart version, context named, waits, and recovers from an interrupted install as `InstallArgoCD` does.
  - `TestUpInstallsRolloutsBeforeServices`.
  - `TestServicesRemoveLast`: `PruneLast=true` is set.
  - `TestAlerts`: `ServiceDown` uses the Rollouts metric. `ServiceFailing` leaves out `role="canary"`. The promtool cases gain a rejected release on a quiet service, where only the new version failed: **no** `ServiceFailing`, because Discord should get one message.
  - `TestDashboardUsesMetricsThatServicesHave`: covers the two new panels, "Requests by version" and "Release progress".
- [ ] **Step 3:** Run `go test ./...`. Expected: FAIL.
- [ ] **Step 4:** Implement.
- [ ] **Step 5:** Run `go test ./...`. Expected: PASS.
- [ ] **Step 6:** Commit: `Install Argo Rollouts with launchpad up`

### Task 4: Discord explains

**Files:** Modify `internal/platform/alerts.go`, `alerts_test.go`, `manifests/rollouts-values.yaml`, `rollouts_test.go`, `internal/cli/up.go`, `up_test.go`, `chart/templates/rollout.yaml`.

**Interfaces:**
- Consumes: the checks' names from Task 2
- Produces: alert `ReleaseUndone` with the labels `alertname`, `service` and `version`, and the annotation `summary`; `func (p Platform) UpdateAlertSettings(ctx context.Context) error`

The Rollout subscribes through `notifications.argoproj.io/subscribe.on-aborted.alerts`. Rollouts posts to `http://monitoring-kube-prometheus-alertmanager.monitoring:9093/api/v2/alerts`, so the Discord address stays in one place.

```text
demo-shop: release e4f5a6b was undone. a1b2c3d keeps running.
41% of requests failed while it had 10% of the traffic. The limit is 5%.
```

| Check | Second line |
|---|---|
| `failures` | `41% of requests failed while it had 10% of the traffic. The limit is 5%.` |
| `slowness` | `The slowest 5% of requests took 0.8 seconds or more while it had 10% of the traffic. The limit is 0.5 seconds.` |
| `running` | `It did not start, or it stopped. launchpad status demo-shop says more.` |

The share comes from the failed run's label `step-index` (1 is 10%, 3 is 50%). The old version's quotation marks are removed. Without an old version, the first line ends after "undone". The limits come from annotations on the Rollout.

- [ ] **Step 1: Write the failing tests**
  - `TestMessage`: renders the template with the same functions as Rollouts (`github.com/Masterminds/sprig/v3` v3.3.0, used by tests only), for all three checks, for no runs at all, and for a run without `old-version`. Each result is valid JSON with exactly the text above.
  - `TestAlertSettings`: `ReleaseUndone` has its own route, is sent at once, never as "solved", and is grouped by `service` and `version`. Without a webhook nothing is sent.
  - `TestUpdateAlertSettings`: the webhook from the existing Secret survives, and is in no argument, output or error. A Secret that cannot be read makes `up` ask again.
- [ ] **Step 2:** Run `go test ./internal/...`. Expected: FAIL.
- [ ] **Step 3:** Implement. `up` calls `UpdateAlertSettings` when settings exist.
- [ ] **Step 4:** Run `go test ./internal/...`, and Alertmanager's own `amtool check-config` on both forms. Expected: PASS.
- [ ] **Step 5:** Commit: `Say in Discord why a release was undone`

### Task 5: `status` explains

**Files:** Create `internal/service/release.go`, `release_test.go`. Modify `status.go`, `status_test.go`, `world_test.go`, `internal/cli/status.go`, `status_test.go`.

**Interfaces:**
- Consumes: names from Tasks 1 and 2
- Produces:

```go
type release struct {
	stable, newest string // versions
	sameVersion    bool   // only the settings differ
	share          int    // percent of the traffic that the newest one gets
	rejected       bool
	reason         string // as in Discord, or why it waits
	done           bool
}
func (m Manager) releases(ctx context.Context) (map[string]release, error)
func (m Manager) judged(ctx context.Context, name string) (map[string]bool, error) // version: passed every step
```

One `kubectl get rollouts,replicasets,analysisruns -n services -o json` answers for every service. `Status` gains `Rejected, Reason string`. A rejected release leaves the service itself healthy.

```text
demo-shop      running a1b2c3d   healthy
               rejected e4f5a6b: 41% of requests failed at the 10% step
payments-api   running a1b2c3d   healthy
               releasing 9f8e7d6: 50% of the traffic
```

- [ ] **Step 1: Write the failing tests**
  - `TestStatusRejected`: one case per check, with the wording of Task 4.
  - `TestStatusReleasing`: 10% and 50%.
  - `TestStatusWaitsForMeasurements`: after two failed readings, `releasing 9f8e7d6: waiting at 10%, because Prometheus gives no measurements`.
  - `TestStatusRejectedSettings`: the same version on both sides prints `rejected the new settings: …`.
  - `TestStatusOldCopiesAfterRelease`: old copies stay for 30 seconds after a release. The service is healthy, not "replacing".
  - `TestStatusCrashingRelease`: names the crash from the copy's own state while the copy still exists.
  - `TestStatusBeforeUp`: a cluster without Rollouts still works as in stage 2 and says to run `launchpad up`.
- [ ] **Step 2:** Run `go test ./internal/service ./internal/cli`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the same. Expected: PASS.
- [ ] **Step 5:** Commit: `Show releases and why they were rejected`

### Task 6: `rollback` skips rejected versions

**Files:** Modify `internal/service/rollback.go`, `rollback_test.go`.

**Interfaces:**
- Consumes: `releases`, `judged`
- Produces: `func target(versions []string, now Status, passed map[string]bool) (string, bool)`

A version with checks in the cluster that did not pass all of them is never returned to. A version without any, for example after `down` and `up`, counts as before.

- [ ] **Step 1: Write the failing tests**
  - `TestRollbackSkipsRejected`: history A, B, C, where B was rejected and C runs: goes to A.
  - `TestRollbackSkipsReplaced`: B was replaced halfway through its steps: goes to A.
  - `TestRollbackAfterRejection`: B was rejected while A runs: Git returns to A, without a wait of a minute.
  - `TestRollbackDuringRelease`: B has 10%: goes to A.
  - `TestRollbackUnknownPast`: no checks in the cluster: behaves as in stage 2.
  - `TestRollbackNothingLeft`: every earlier version was rejected: says so and writes nothing.
- [ ] **Step 2:** Run `go test ./internal/service`. Expected: FAIL.
- [ ] **Step 3:** Implement. `waitFor` finishes when the release is done, not when the last old copy is gone.
- [ ] **Step 4:** Run `go test ./...`. Expected: PASS.
- [ ] **Step 5:** Commit: `Never roll back to a rejected version`

### Task 7: Publish v0.3.0 and the demo

**Files:** Modify the version in `internal/cli/root.go`, `chart/Chart.yaml`, `services.yaml` and the template; `e2e/e2e_test.go`. In `demo-shop`: create `app/fault.py`, `tests/test_fault.py`; modify `app/main.py`, `.github/workflows/deploy.yml`, `.github/dependabot.yml`.

`app/fault.py` holds `FAULT = "none"`, or `"errors"` (40% of answers are 500) or `"slow"` (0.8 seconds each). It only acts inside Kubernetes. Otherwise the demo's own tests would stop the release on GitHub. `/healthz` is never affected.

- [ ] **Step 1: Ask the owner** for a yes to: pushing the branch and tag `v0.3.0`, running `launchpad up` on the real cluster, and five pull requests in `demo-shop` (move to v0.3.0; errors; slow; two that remove the fault again).
- [ ] **Step 2:** Push, tag, and wait for GitHub's tests. Expected: PASS.
- [ ] **Step 3:** With steady traffic, run `launchpad up`, then merge the move to v0.3.0. Expected: no question about the webhook, and no failed request.
- [ ] **Step 4:** Merge "errors". Expected: undone without a person, one Discord message, `status` names the reason, no `ServiceFailing`. Then `launchpad rollback demo-shop` returns Git to the running version.
- [ ] **Step 5:** Merge "none" again. Expected: completes in about two and a half minutes, and nothing is undone. Then "slow", with the same expectations as step 4, and "none" again.
- [ ] **Step 6:** Add `TestReleases` to `e2e`, behind the flag `-releases`, because it takes about ten minutes. In a throwaway cluster it covers healthy, failing, slow, crashing twice in a row, and missing measurements. It never touches the real cluster. Run it. Expected: PASS.
- [ ] **Step 7:** Commit: `Release 0.3.0`

### Task 8: Measure and document

**Files:** Modify `README.md`

- [ ] **Step 1: Detect and recover.** Three failing releases, timed from the first request that the bad version answers to the decision, and to the last such request. They run as a temporary Argo CD application with `demo-shop`'s two existing images, so that nothing more is merged.
- [ ] **Step 2: The comparison.** The same bad image and the same traffic of 10 requests a second for 5 minutes, once with chart v0.2.0 (ordinary) and once with v0.3.0 (gradual). Count failed requests. State that the ordinary one fails until a person acts, so its number grows with time.
- [ ] **Step 3: Memory**, five readings while idle and five during a release. Expected: 6 GB or less.
- [ ] **Step 4:** Remove the temporary application.
- [ ] **Step 5:** Update the README: what happens to a bad release, the Discord message, results with their method, a screenshot of the dashboard during an undone release, limits, and the stage table. Remove "in progress" from the repository's description, after asking.
- [ ] **Step 6:** Run every test. Commit: `Document stage 3`. Ask before pushing.

## Needed from the owner

| When | What |
|---|---|
| Before Task 1 | Approval of this plan, including installing Argo Rollouts in the cluster |
| Task 7 | Yes to pushing `v0.3.0`, updating the real cluster and five pull requests in `demo-shop` |
| Task 7 | A look at Discord: did the messages arrive? |
| At the end | Yes to pushing the README, the new repository description and merging into `main` |

No new repository, token or webhook is needed.

## Limits to state in the README

- Git still names a rejected version until the next merge or `launchpad rollback`, as the design says.
- The checks only see what the tested pages do. A fault on a page that nobody requests during those two minutes goes through.
- With two copies, a release briefly needs memory for a third.
- While measurements are missing, the new version keeps its 10% or 50% until they return or someone runs `rollback`.
