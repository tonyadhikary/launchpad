# Launchpad

[![Tests](https://github.com/tonyadhikary/launchpad/actions/workflows/ci.yml/badge.svg)](https://github.com/tonyadhikary/launchpad/actions/workflows/ci.yml)

A small developer platform that runs on one laptop. One command builds a Kubernetes cluster with deployment and
monitoring. After that, a merged change goes live by itself.

![Grafana dashboard with requests, failures, response time and running version of the demo shop](docs/images/stage-1-dashboard.png)

*Two releases of the [demo shop](https://github.com/tonyadhikary/demo-shop) under steady traffic. None of the
requests failed.*

| Stage | What it adds | Status |
|---|---|---|
| 1. Foundation | The cluster, automatic releases and a dashboard | Works |
| 2. Platform | `launchpad new`: one command creates a new service. Also `status`, `rollback`, `delete` and alerts | Not built yet |
| 3. Self-healing | A bad release is noticed and undone without a person | Not built yet |

## How a change goes live

```mermaid
flowchart LR
    merge([Merged change]) --> ci
    subgraph github[GitHub]
        ci[Actions<br>test, build, scan] -->|image| registry[Image registry]
        ci -->|new version| repo[Service repository]
        state[launchpad-state<br>list of services]
    end
    subgraph laptop[Cluster on the laptop]
        argo[Argo CD] -->|updates| service[Service]
        service -->|numbers| prometheus[Prometheus] --> grafana[Grafana]
    end
    repo -->|read by| argo
    state -->|read by| argo
    registry -->|downloaded by| service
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
- Fork [launchpad-state](https://github.com/tonyadhikary/launchpad-state). In `services/demo-shop.yaml`, replace
  `tonyadhikary` with your user name.
- Fork [demo-shop](https://github.com/tonyadhikary/demo-shop) and turn on workflows in its Actions tab. Then replace
  `tonyadhikary` in `deploy/values.yaml` and `.github/workflows/deploy.yml`, in one commit. That commit builds your
  first image. Wait until its Deploy run has finished.

**2. Start.** Open a new terminal, with your own user name in the second line:

```powershell
gh auth login -s workflow
git clone https://github.com/YOUR-NAME/launchpad.git
cd launchpad
go run . up
```

`up` asks for a GitHub token, which the cluster uses to download your images. Create a
[classic token with only `read:packages`](https://github.com/settings/tokens/new?scopes=read:packages&description=launchpad).
A token that can do more is refused. It is stored only in the cluster.

| Address | What it shows |
|---|---|
| http://demo-shop.localhost:8080 | The demo shop and its running version |
| http://grafana.localhost:8080/d/launchpad-services | Dashboard, no login needed |
| http://argocd.localhost:8080 | What is deployed. `up` prints how to get the password |

All of them can be reached only from your own computer.

| Command | What it does |
|---|---|
| `go run . up` | Creates everything, starts it after a restart, or finishes an interrupted attempt |
| `go run . up --new-token` | Replaces an expired token |
| `go run . down` | Deletes the cluster and the token in it. Your repositories stay |

## Measured results

On a laptop with 16 GB of memory and 12 processor threads, 27 December 2026.

| Measure | Result | Method |
|---|---|---|
| Merge to live | 180 and 213 seconds | Two merges, from the merge to the first answer from the new version |
| Failed requests during a release | 0 of 1,571 | About 4 requests a second during both merges |
| Memory for the whole cluster | 4.1 to 4.3 GB | Five readings of `docker stats`, a minute apart, while idle |
| First install | About 6 minutes | One run, mostly downloads |
| Running `up` again | 47 seconds, no service restarted | One run |

**Where the merge time goes:** GitHub took 67 and 94 seconds to test, build, scan and record the version. Argo CD
then took 99 and 105 seconds to notice it. It looks every 60 seconds, but also remembers the last answer for 60
seconds, so this can take up to two minutes. Starting the new version took about 14 seconds.

## Decisions and trade-offs

- **Fetching instead of pushing.** GitHub could deploy faster by connecting to the cluster, but the laptop would have
  to accept connections from the internet.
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

`go run . down` deletes the cluster. Then delete the token in your
[GitHub settings](https://github.com/settings/tokens).

## More

- [Design](docs/superpowers/specs/2026-12-27-launchpad-design.md)
- [Stage 1 plan](docs/superpowers/plans/2026-12-27-stage-1-foundation.md)
