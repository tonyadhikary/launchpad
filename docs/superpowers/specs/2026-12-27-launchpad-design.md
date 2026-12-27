# Launchpad design

Status: approved 27 December 2026.

"Agreed" marks what was chosen in conversation. Everything marked "my call" is a proposal that can be changed.

## What it is

Launchpad is a small developer platform. One command takes a developer from nothing to a running, monitored
service. After that, every merged change deploys by itself, and a bad release is undone by itself.

```text
> launchpad new payments-api --template python

✓ Repository created from template
✓ Tests, image build and security scan set up
✓ Deployed to the local cluster
✓ Dashboard and alerts added

Live at http://payments-api.localhost:8080
```

**Why:** a portfolio project for cloud and DevOps internships. It fills three gaps in the current portfolio
(Kubernetes, automated deployment, monitoring) and gives Go a real use. The purpose is my reading, not something
stated outright.

## Goals

- `launchpad new` produces a live service with tests, a scan, a dashboard and alerts, with no manual steps.
- A faulty release is detected and rolled back without a person.
- Each of the three stages works and can be shown on its own.
- Results are measured, with the method written down.
- It costs nothing to run.

## Not included

A web portal, user accounts, paid cloud hosting, more than one cluster, extra templates, databases for services,
and pull request previews.

## What would make it a failure

- Many half-working tools instead of one journey that works every time.
- A demo that only works on a good day.
- Claims or numbers that were not measured.
- Code that its owner cannot explain in an interview.

## Constraints

- Windows 11 laptop, 16 GB of memory, Docker Desktop. Target for the whole cluster: 6 GB or less (my call).
- Free services only: public GitHub repositories, GitHub Actions and GitHub's image registry.
- GitHub cannot reach the laptop, so the cluster must fetch changes rather than have them pushed to it.
- Git commits and pull requests carry no AI attribution.

## Approaches considered

| Approach | Trade-off |
|---|---|
| Self-healing releases only | Finished sooner, but no Go and a smaller story |
| Developer platform only | Strong story, but releases are ordinary and can break users |
| **Combined, in three stages (chosen)** | Longest, but each stage stands alone and the last two build on the first |

## How it fits together

```mermaid
flowchart LR
    dev([Developer]) -->|launchpad new| cli[launchpad command]
    cli -->|creates| repo[Service repository]
    cli -->|adds an entry| state[launchpad-state repository]
    repo --> ci[GitHub Actions: test, build, scan]
    ci -->|pushes image| images[GitHub image registry]
    ci -->|writes new version| repo
    subgraph laptop[Local cluster]
        argo[Argo CD] --> rollout[Argo Rollouts]
        rollout --> svc[Service]
        svc --> prom[Prometheus and Grafana]
        prom -->|healthy or not| rollout
    end
    state --> argo
    repo --> argo
    images --> svc
    rollout -->|explains rollbacks| discord[Discord]
```

### Repositories

| Repository | Holds |
|---|---|
| `launchpad` | The Go command, cluster setup, shared Helm chart, shared workflow, Python template |
| `launchpad-state` | One small file per service. This is the list of what should be running |
| One per service | Application code, its workflow, and `deploy/values.yaml` with the version to run. `demo-shop` is one of these |

Services share one Helm chart. A service repository holds only its settings, so an improvement to the chart reaches
every service. Argo CD uses a tagged chart version, so a chart edit cannot change running services by accident.

### Tools (my calls)

| Job | Choice | Why |
|---|---|---|
| Local cluster | k3d | Light, runs in Docker, includes Traefik |
| Deploy from Git | Argo CD | Fetches changes itself, so nothing needs access to the laptop |
| Gradual rollout | Argo Rollouts with Traefik | Splits traffic by percentage and has built-in checks |
| Monitoring | Prometheus, Alertmanager, Grafana | Standard, and Rollouts can query Prometheus |
| Image scan | Trivy | Free, runs in GitHub Actions |
| Template | Python with FastAPI | Python is already a known language |

Every tool, chart and GitHub Action is pinned to an exact version. Actions are pinned by commit, not by tag.

## The command

| Command | What it does |
|---|---|
| `launchpad up` | Checks prerequisites, creates the cluster, installs the tools. Safe to run again |
| `launchpad down` | Deletes the cluster only. Git still describes everything, so `up` restores it |
| `launchpad new <name>` | Creates the repository, waits for its first build, registers it, waits until it responds |
| `launchpad status [name]` | Shows running version, health, and any rejected release |
| `launchpad rollback <name>` | Commits the previous good version to Git |
| `launchpad delete <name>` | Stops the service and archives its repository. It never deletes code, so the name stays taken |

`up` and `down` are my additions, because the other commands need a cluster.

Rules:

- `new` says that it will create a **public** repository, and asks before doing so. `delete` also asks. `--yes` skips
  the question.
- Names are lowercase letters, digits and hyphens, 3 to 40 characters, and not already used.
- If `new` stops halfway, running it again continues from the unfinished step. It only continues in a repository
  that Launchpad created, and refuses to touch any other.
- Every failure says which step failed, why, and what to do next.
- Addresses use port 8080, because Windows' own web server holds port 80 on this laptop. They end in `.localhost`, which browsers send to the same computer. The command itself connects to
  `127.0.0.1` and does not depend on Windows resolving the name.

## What happens on a merge

1. GitHub Actions runs the tests, builds the image and scans it. A failed test or a critical vulnerability that has a
   fix stops here.
2. The image is pushed, labelled with the commit that produced it.
3. The workflow writes that version to `deploy/values.yaml` in the same repository. Its built-in token can do this,
   so services need no extra secret.
4. Argo CD notices the change and starts the rollout.

The workflow ignores changes that touch only `deploy/`. Otherwise a rollback commit would start a new build. Only one
build per service runs at a time, so an older build cannot overwrite a newer version.

## Self-healing releases

- Traffic to the new version: 10%, then 50%, then 100%. **Agreed.**
- Each of the first two steps lasts one minute, with a check every 15 seconds. My call.
- A check fails if more than 5% of requests fail, or if the slowest 5% take longer than 500 ms. My call. A service
  can change these limits.
- The same limit counts for each page with three or more failures in a minute. A version also fails if it is not ready
  within a minute, restarts more than once, or finishes no request for a minute.
- Two failed checks stop the release and return all traffic to the old version.
- A quiet service would give nothing to judge. During a rollout, a small job therefore sends steady read-only
  requests to the new version, using paths listed in the service's settings.
- If the measurements are missing, for example because Prometheus is down, the rollout pauses and reports it. It
  neither continues nor claims that the release was bad.
- A service's first release has no older version to return to, so it goes straight to 100%.

After an automatic rollback, Git still names the rejected version while the cluster runs the old one. This is how Argo
Rollouts works. `launchpad status` states it plainly:

```text
payments-api   running a1b2c3d   healthy
               rejected e4f5a6b: 31% of requests failed at the 10% step
```

A new merge replaces the rejected version. `launchpad rollback` has two cases: after a rejected release it sets Git to the
version already running, and otherwise it goes back to the last version that completed a rollout. That skips the
checks only if the version passed them with the same settings. After rejected settings it refuses, because it changes
only the version. If there is no earlier
version, it says so and changes nothing.

Discord gets one message per rollback: the service, both versions, the check that failed, its value and its limit.

## Dashboard and alerts

One Grafana dashboard covers every service, chosen by name: requests, failures, response time, current version and
rollout progress. Each service gets two alerts, for a high failure rate and for being down. Alerts go to Discord.

## The demo

`demo-shop` is a service made with the Python template, plus a setting that makes it fail or respond slowly. The
fault setting is in the demo's own code, not in `deploy/` or the template, so changing it goes through a normal build.
The demo merges a broken version and shows the dashboard while the release
is undone.

## Secrets and safety

- GitHub access uses the GitHub CLI's own login. Launchpad stores no GitHub password or token itself.
- Images on a personal account start private, and the cluster must be able to read them. `launchpad up` asks for a
  separate GitHub token that can only read packages. The owner creates and types it; it is kept only in the cluster, so
  `up` asks again after `down`. `launchpad status` reports an expired token as the cause when images cannot be read.
- The Discord webhook is entered the same way. Neither value is ever written to Git, logs or command history.
- The cluster and its dashboards listen only on `127.0.0.1`.
- Services run as a non-root user with memory and processor limits.

## Stages

| Stage | Finished when |
|---|---|
| 1. Foundation | `up` builds the cluster from nothing, a merge to `demo-shop` goes live by itself, and Grafana shows its traffic |
| 2. Platform | `new`, `status`, `rollback` and `delete` work for a fresh service, and an interrupted `new` recovers |
| 3. Self-healing | A failing and a slow release are both undone without a person, a healthy one is not, and Discord explains why |

Alerts and Discord arrive in stage 2, with the commands that create services.

Each stage gets its own build plan, written once the previous stage works. In stages 1 and 2, services use ordinary
Kubernetes deployments. Stage 3 switches them over through the shared chart.

## Testing

- **Command:** Go tests with a stand-in for GitHub, including a failure at every step of `new`.
- **Template:** its own tests, plus a check that a generated service builds and passes.
- **Chart:** rendered and validated on every push.
- **Whole system:** a scripted run on a real local cluster, covering healthy, failing, slow and missing-measurement
  releases.

## Measurements

| Measure | Method |
|---|---|
| Time from command to live service | Several `new` runs, including the GitHub build |
| Same setup by hand | The owner follows a written checklist once, timed, and reported as a single run |
| Time to detect and to recover | Repeated failing releases, timed from when the bad version first gets traffic |
| Failed requests | The same broken release and the same traffic, with an ordinary deployment and with a gradual one |
| Memory used | Whole cluster, idle and during a rollout |

## Left to the builder

Internal Go structure, exact versions, check queries, dashboard layout, and the wording of messages, within the rules
above.

## Needed from the owner

- Approval before anything is installed: GitHub CLI, k3d and Helm.
- Signing in to GitHub, creating the package-reading token, and creating a Discord webhook.
- Approval before the first public repositories are created.
- The name. "Launchpad" is also the name of Ubuntu's development site, so search results will overlap.
