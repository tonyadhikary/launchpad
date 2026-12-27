# Launchpad

[![Tests](https://github.com/tonyadhikary/launchpad/actions/workflows/ci.yml/badge.svg)](https://github.com/tonyadhikary/launchpad/actions/workflows/ci.yml)

A small developer platform that runs on one laptop. `launchpad up` builds a Kubernetes cluster with deployment and
monitoring. `launchpad new payments-api` then creates a service with its own repository, tests, security scan, address,
dashboard and alerts. After that, every merged change goes live by itself.

![Grafana dashboard with requests, failures, response time and running version of the demo shop](docs/images/stage-1-dashboard.png)

*Two releases of the [demo shop](https://github.com/tonyadhikary/demo-shop) under steady traffic. None of the
requests failed.*

| Stage | What it adds | Status |
|---|---|---|
| 1. Foundation | The cluster, automatic releases and a dashboard | Works |
| 2. Platform | `launchpad new`: one command creates a new service. Also `status`, `rollback`, `delete` and alerts | Works |
| 3. Self-healing | A bad release is noticed and undone without a person | Not built yet |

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
        argo[Argo CD] -->|updates| service[Service]
        service -->|numbers| prometheus[Prometheus]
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
| `launchpad status` | Shows what runs, and why a new version does not |
| `launchpad rollback NAME` | Goes back one version, but never to one that was rolled back from |
| `launchpad delete NAME` | Stops a service and archives its repository. The code stays |
| `launchpad up --new-token` | Replaces an expired token |
| `launchpad up --new-webhook` | Sets or replaces the Discord webhook |
| `launchpad down` | Deletes the cluster and the secrets in it. Your repositories stay |

When a new version keeps crashing, the old one keeps answering, and `status` says so:

```text
demo-shop          running 8a42d06   healthy
launchpad-test-1   running 140b2d6   healthy
                   waiting for 2b6534d: it keeps crashing after it starts
```

"Healthy" means that the health check passes. A version that passes it but answers with errors is what the alerts are
for: one when more than 5% of requests fail, one when no copy runs.

## Measured results

On a laptop with 16 GB of memory and 12 processor threads, 27 December 2026.

| Measure | Result | Method |
|---|---|---|
| `launchpad new` until the service answers | 144, 150 and 152 seconds | Three new services, one after another |
| `launchpad rollback` until the old version answers | 14, 15 and 15 seconds | One rollback on each of the three. After 22 seconds the newer version had stopped answering |
| Failed requests during a rollback | 0 of 853 | About 9 requests a second during the three rollbacks |
| An alert reaches Discord | About 2 minutes | One version that answered only with errors, from the first request to the delivery reported by Alertmanager |
| Merge to live | 180 and 213 seconds | Two merges, from the merge to the first answer from the new version |
| Failed requests during a release | 0 of 1,571 | About 4 requests a second during both merges |
| Memory for the whole cluster | 4.6 to 4.7 GB | Five readings of `docker stats`, a minute apart, while idle with four services |
| First install | About 6 minutes | One run, mostly downloads |
| Running `up` again | 47 seconds, no service restarted | One run |

**Where the time of `new` goes:** about 12 seconds to create the repository and its code, 110 to 117 seconds for the
first tests, build and scan on GitHub, and about 21 seconds to start it.

**Where the merge time goes:** GitHub took 67 and 94 seconds to test, build, scan and record the version. Argo CD
then took 99 and 105 seconds to notice it. It looks every 60 seconds, but also remembers the last answer for 60
seconds, so this can take up to two minutes. Starting the new version took about 14 seconds.

## Decisions and trade-offs

- **Fetching instead of pushing.** GitHub could deploy faster by connecting to the cluster, but the laptop would have
  to accept connections from the internet.
- **`new`, `rollback` and `delete` keep no notes of their own.** Each step looks at GitHub and the cluster to see
  whether it is already done. That is why an interrupted command can simply be run again. The tests cut the connection
  at every single call to check it.
- **A rollback is a commit.** So Git still says what runs, and the history shows who went back and when. The price is
  that a rollback needs GitHub to be reachable.
- **`rollback` cannot tell whether an old version ever worked,** except when it still runs. Ordinary deployments keep
  no record of that. Running it again goes back further.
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

## Remove everything

`launchpad down` deletes the cluster. Then delete the token in your
[GitHub settings](https://github.com/settings/tokens). If you gave it a Discord webhook, delete that in the
channel's settings too.

## More

- [Design](docs/superpowers/specs/2026-12-27-launchpad-design.md)
- [Stage 1 plan](docs/superpowers/plans/2026-12-27-stage-1-foundation.md)
- [Stage 2 plan](docs/superpowers/plans/2026-12-27-stage-2-platform.md)
- [Adding a service without Launchpad](docs/by-hand.md), a checklist for a fair comparison. Not timed yet
