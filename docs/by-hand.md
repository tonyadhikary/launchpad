# Adding a service without Launchpad

This list gives a fair time to compare with `launchpad new`. It asks for the same result, by hand, with the ordinary
tools. The cluster, Argo CD and monitoring already run, so neither side has to install them.

## Rules

- The app is given: use the `app` and `tests` folders and the two `requirements` files from
  [template/python](../template/python), and nothing else from this repository.
- Documentation, web search and your own older projects are allowed.
- Start the clock before step 1. Stop it when every check has passed. Breaks do not count.
- Call the service `by-hand-1`.

## Steps

| # | Step | Done when |
|---|---|---|
| 1 | Create a public GitHub repository and add the app | The code is on `main` |
| 2 | Write a Dockerfile whose program does not run as root | `docker run` answers on `/healthz` |
| 3 | Write a workflow that runs the linter and tests, builds the image, scans it for critical vulnerabilities and pushes it to ghcr.io | A pull request with a failing test turns red, and a push to `main` adds an image |
| 4 | Make the workflow write the new version into Git after each push to `main`, without starting itself again | One commit from the workflow follows each push |
| 5 | Write the Kubernetes files: two copies, resource limits, health checks, a read-only file system, a service, and the address `by-hand-1.localhost`. Use the namespace `services`, which already has the secret `ghcr` for downloading images | `kubectl apply --dry-run=server` accepts them |
| 6 | Add an Argo CD application that follows the repository | Argo CD shows it as synced and healthy |
| 7 | Let Prometheus collect its numbers | `http_requests_total{service="by-hand-1"}` has a value |
| 8 | Add two alerts: more than 5% of requests fail, and no copy is running | Both are listed under Prometheus' rules |
| 9 | Check the whole chain | A merged change is live at `http://by-hand-1.localhost:8080` without another step |

## Afterwards

Write down the time, then remove the service:

```powershell
kubectl --context k3d-launchpad delete application by-hand-1 -n argocd
kubectl --context k3d-launchpad delete deployment,service,ingress,servicemonitor,prometheusrule by-hand-1 -n services
```

Archive the repository in its settings on GitHub.
