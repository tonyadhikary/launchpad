# Launchpad

A small developer platform that runs on one computer. The aim: one command takes you from nothing to a running,
monitored service, every merged change deploys by itself, and a bad release is undone by itself.

**Status:** in progress. Stage 1 of 3, the foundation, is being built. The command only prints its version so far.

- [Design](docs/superpowers/specs/2026-12-27-launchpad-design.md)
- [Stage 1 plan](docs/superpowers/plans/2026-12-27-stage-1-foundation.md)

## Run the tests

You need Go 1.23 or newer.

```powershell
go test ./...
```
