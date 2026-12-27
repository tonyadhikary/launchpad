# Launchpad

[![Tests](https://github.com/tonyadhikary/launchpad/actions/workflows/ci.yml/badge.svg)](https://github.com/tonyadhikary/launchpad/actions/workflows/ci.yml)

A small developer platform that runs on one laptop. `launchpad up` builds a Kubernetes cluster with deployment and
monitoring. `launchpad new payments-api` then creates a service with its own repository, tests, security scan, address,
dashboard and alerts. After that, every merged change goes live step by step, and a bad one is undone without a person.

**The same broken version, released twice under the same traffic for five minutes:**

| | Failed requests |
|---|---|
| Ordinary release | 1,190 of 3,001, and counting until somebody notices |
| Launchpad | 14 of 3,001. Undone after 47 seconds |

![Grafana dashboard: a bad version of the demo shop gets a little traffic and disappears, then a good one takes over](docs/images/stage-3-undone-release.png)

*The [demo shop](https://github.com/tonyadhikary/demo-shop). At 23:56 a version that fails 40% of its requests (blue)
is undone. At 00:02 the repaired one (yellow) takes over from the old one (green). The checks send requests of their
own, so the new version answers more than its 10% or 50%.*

| Stage | What it adds | Status |
|---|---|---|
| 1. Foundation | The cluster, automatic releases and a dashboard | Works |
| 2. Platform | `launchpad new`: one command creates a new service. Also `status`, `rollback`, `delete` and alerts | Works |
| 3. Self-healing | A bad release is noticed and undone without a person | Works |

## How a change goes live

```mermaid
flowchart TB
    merge([Merged change]) --> ci
    subgraph github[GitHub]
        ci[Actions<br>test, build, scan] -->|image| registry[Image registry]
        ci -->|new version| repo[Service repository]
        state[launchpad-state<br>list of services]
    end
    subgraph laptop[Cluster on the laptop]
        argo[Argo CD] -->|new version| rollouts[Argo Rollouts]
        rollouts -->|more traffic, or back| service[Service]
        service -->|numbers| prometheus[Prometheus]
        prometheus -->|checks| rollouts
        rollouts -->|undone, and why| alerts
        prometheus --> grafana[Grafana<br>dashboard]
        prometheus --> alerts[Alertmanager]
    end
    repo -->|read by| argo
    state -->|read by| argo
    registry -->|downloaded by| service
    alerts -->|message| discord([Discord])
```

- **GitHub never connects to the laptop.** Argo CD fetches changes, so no port has to be opened.
- **Git decides what runs.** The version is a line in the service's own repository. A change made directly in the
  cluster is put back.
- **The scanned image is the one that runs.** A failing test, a critical vulnerability with a known fix, or a system
  that no longer gets security fixes stops the release.
- **Services share one chart and one workflow.** A service repository holds only its code and a few settings.

## What happens to a bad release

A new version starts beside the old one. It gets 10% of the traffic for a minute, then 50% for a minute, then all of
it. Every 15 seconds these things are checked, and the second failure of a check sends all traffic back to the old
version:

| Check | Limit |
|---|---|
| Failed requests, of all pages together | 5% |
| Failed requests of a single page, if there are three or more in a minute | 5% |
| Time in which 95% of the requests are answered | 0.5 seconds |
| It answers at all | No finished request for a minute |
| It starts within a minute and keeps running | Not ready, or restarted more than once |

A service can choose its own limits in `deploy/values.yaml`. A new limit also gives an undone version another chance.
The checks also send a few requests themselves, so a service that nobody is using at the moment is judged too.

Discord gets one message:

```text
demo-shop: release c4f1be0 was undone. 5fe9741 keeps running.
41% of requests failed while it had 10% of the traffic. The limit is 5%.
```

`launchpad status` shows a release on its way, or why it was undone:

```text
demo-shop   running 5fe9741   healthy
            rejected c4f1be0: 41% of requests failed while it had 10% of the traffic. The limit is 5%
```

**What it does not do:**

- **Git still names the undone version** until the next merge or `launchpad rollback NAME`. If only settings were
  undone, `rollback` refuses, because it changes only the version. Undo the last change of `deploy/values.yaml`.
- **It sees only what is requested.** A fault on a page that hardly anybody opens during those two minutes goes
  through. The checks open `/`, and `probePaths` in `deploy/values.yaml` adds more pages.
- **It does not compare with the old version.** A page that was already broken before keeps every release back that
  does not repair it.
- **Without measurements it waits.** If Prometheus stops, the new version keeps its 10% or 50% until Prometheus is
  back or someone runs `rollback`.
- **Some visitors notice.** Requests that reach the new version can fail until it is undone.
- **It needs memory for twice the copies** of the service at the end of a release.

## Run it

You need Windows with [Docker Desktop](https://www.docker.com/products/docker-desktop/),
[Git](https://git-scm.com/downloads/win) and [Go](https://go.dev/dl/) 1.23 or newer, about 5 GB of free memory, and
these tools:

```powershell
winget install -e --id k3d.k3d
winget install -e --id Helm.Helm
winget install -e --id GitHub.cli
```

**1. Make your own copies.** Launchpad runs what is in *your* GitHub account, so it needs public copies there:

- Fork this repository and untick "Copy the main branch only", because the version tags are needed too.
- Fork [launchpad-state](https://github.com/tonyadhikary/launchpad-state) and delete `services/demo-shop.yaml` in it.
  That file names a service of mine.

**2. Start.** Open a new terminal, with your own user name in the second line:

```powershell
gh auth login -s workflow
git clone https://github.com/YOUR-NAME/launchpad.git
cd launchpad
go install .
launchpad up
```

`up` asks for a GitHub token, which the cluster uses to download your images. Create a
[classic token with only `read:packages`](https://github.com/settings/tokens/new?scopes=read:packages&description=launchpad).
A token that can do more is refused. It is stored only in the cluster.

Then it asks for a Discord webhook, which is where alerts go. Press Enter to do without.

**3. Create a service.** Choose your own name for it:

```powershell
launchpad new payments-api
```

This creates a **public** repository in your account, after asking you.

| Address | What it shows |
|---|---|
| http://payments-api.localhost:8080 | Your service and its running version |
| http://grafana.localhost:8080/d/launchpad-services | Dashboard, no login needed |
| http://argocd.localhost:8080 | What is deployed. `up` prints how to get the password |

All of them can be reached only from your own computer.

| Command | What it does |
|---|---|
| `launchpad up` | Creates everything, starts it after a restart, or finishes an interrupted attempt |
| `launchpad new NAME` | Creates a service and waits until it answers. Run it again to finish an interrupted attempt |
| `launchpad status` | Shows what runs, how far a release is, and why one was undone |
| `launchpad rollback NAME` | Goes back one version, but never to one that was undone or rolled back from |
| `launchpad delete NAME` | Stops a service and archives its repository. The code stays |
| `launchpad up --new-token` | Replaces an expired token |
| `launchpad up --new-webhook` | Sets or replaces the Discord webhook |
| `launchpad down` | Deletes the cluster and the secrets in it. Your repositories stay |

"Healthy" means that the health check passes. Outside a release, two alerts watch a service: one when more than 5% of
its requests fail, one when no copy runs.

## Measured results

On a laptop with 16 GB of memory and 12 processor threads, 27 and 28 December 2026.

**Releases**, with version 0.3.0 and about 10 requests a second:

| Measure | Result | Method |
|---|---|---|
| A failing version is undone | 47, 27 and 28 seconds | One version that fails 40% of its requests, released three times. From its first answer to the decision |
| Requests that fail meanwhile | 14, 15 and 13 | The same three releases, on a service with two copies |
| The same version in an ordinary release | 1,190 of 3,001 failed | Beside the first of the three, with Launchpad 0.2.0, which replaces all copies. Counted for five minutes from its first answer |
| A good version gets all traffic | 135, 136 and 137 seconds | Three merges in the demo shop, from the start of the release |
| Failed requests during those | 0 of 4,099 | The same three merges |
| Merge to fully live | 237, 275 and 345 seconds | The same three merges |
| `launchpad rollback` after an undone release | 12 and 13 seconds | Two in the demo shop |
| Memory for the whole cluster | 4.6 to 4.8 GB idle, up to 5.0 GB during a release | `docker stats`, 5 readings 20 seconds apart, and 15 during the releases with two more services |
| Running `up` again | 59 seconds, 0 of 1,418 requests failed | One run, which moved the cluster from 0.2.0 to 0.3.0. The requests include the minute after it |

**The checks added in version 0.3.1**, one release each in the demo shop, with about 10 requests a second:

| Measure | Result | Method |
|---|---|---|
| A version that never answers is undone | 97 seconds, 91 requests failed meanwhile | From its first failed request to the decision |
| Settings that ask for more memory than there is are undone | About 80 seconds, no failed requests | From the start of the release |
| `launchpad rollback` of a working version | 24 seconds, no failed requests | To a version that had passed with the same settings |
| Running `up` again | 27 seconds, 0 of 2,278 requests failed | It moved the cluster from 0.3.0 to 0.3.1. The requests include the release that this starts |

**New services and alerts**, with version 0.2.0:

| Measure | Result | Method |
|---|---|---|
| `launchpad new` until the service answers | 144, 150 and 152 seconds | Three new services, one after another |
| `launchpad rollback` of a working version | 14, 15 and 15 seconds, 0 of 853 requests failed | One on each of the three. After 22 seconds the newer version had stopped answering |
| An alert reaches Discord | About 2 minutes | One version that answered only with errors, from the first request to the delivery reported by Alertmanager |
| First install | About 6 minutes | One run of version 0.1.1, mostly downloads |

**Where the time to undo goes:** the first check comes after 15 seconds and the second after 30, so about 30 seconds is
the fastest possible. In the first of the three releases it took a round of checks longer. A version that crashes gets a
minute to start first, so undoing it takes about 80 seconds. One that hangs is judged after the first minute of requests.

**Where the merge time goes:** GitHub took 77 to 109 seconds to test, build, scan and record the version. Argo CD then
took 25 to 99 seconds to notice it. It looks every 60 seconds, but also remembers the last answer for 60 seconds, so
this can take up to two minutes. The gradual release took the rest.

**Where the time of `new` goes:** about 12 seconds to create the repository and its code, 110 to 117 seconds for the
first tests, build and scan on GitHub, and about 21 seconds to start it. A first version has nothing to be compared
with, so it goes live without the steps.

## Decisions and trade-offs

- **Fetching instead of pushing.** GitHub could deploy faster by connecting to the cluster, but the laptop would have
  to accept connections from the internet.
- **`new`, `rollback` and `delete` keep no notes of their own.** Each step looks at GitHub and the cluster to see
  whether it is already done. That is why an interrupted command can simply be run again. The tests cut the connection
  at every single call to check it.
- **A rollback is a commit.** So Git still says what runs, and the history shows who went back and when. The price is
  that a rollback needs GitHub to be reachable.
- **Undoing does not touch Git.** Traffic returns to the old copies, which are still running, so it takes no build and
  no internet connection. The price is that Git names a version that does not run until someone decides what is next.
- **Two failed checks, not one.** One failed check may be chance. The price is 15 seconds more of a bad version.
- **Only `rollback` may skip the checks**, and only for a version that passed them with the same settings, so that it is
  quick. Argo Rollouts can do that by itself, but its rule looks only at the age of a version. It would let an undone
  one through.
- **`rollback` knows which versions passed their checks** only while the cluster remembers them, which is the last 20
  successful and 20 failed checks. An older version may be one that never worked. Running it again goes back further.
- **The job that runs a service's code cannot publish images.** Only the job after it can.
- **No login for Grafana.** Acceptable only because the cluster listens on `127.0.0.1`.
- **A separate, weaker token.** Reusing the GitHub CLI's sign-in would save a step, but would put a token that can
  change repositories inside the cluster.
- **Port 8080.** Windows' own web server often holds port 80.

## Tests

```powershell
go test ./...
```

With the cluster running, this checks the real thing:

```powershell
go test -tags e2e ./e2e
```

This creates a second cluster for about 12 minutes and releases good, failing, slow, hanging and crashing versions in it,
also without measurements. It needs about 3 GB of memory more:

```powershell
go test -tags e2e -timeout 25m -run TestReleases ./e2e -releases
```

## Remove everything

`launchpad down` deletes the cluster. Then delete the token in your
[GitHub settings](https://github.com/settings/tokens). If you gave it a Discord webhook, delete that in the
channel's settings too.

## More

- [Design](docs/superpowers/specs/2026-12-27-launchpad-design.md)
- [Stage 1 plan](docs/superpowers/plans/2026-12-27-stage-1-foundation.md)
- [Stage 2 plan](docs/superpowers/plans/2026-12-27-stage-2-platform.md)
- [Stage 3 plan](docs/superpowers/plans/2026-12-27-stage-3-self-healing.md)
- [Adding a service without Launchpad](docs/by-hand.md), a checklist for a fair comparison. Not timed yet
