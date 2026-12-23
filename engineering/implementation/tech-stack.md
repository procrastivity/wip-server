# Tech stack

**Date**: 2026-12-23

**Status**: draft

---

This page defines the technology stack of Wip Server.

---

## Stack Overview

Wip Server is written in Go 1.27 (toolchain go1.27.4) and built with
`CGO_ENABLED=0`. It serves HTTP through `go.laravel.com` and stores its state in
SQLite through the pure-Go `modernc.org/sqlite` driver. Storage, migrations and
the API behavior come from the shared `wip-sync` module. The conformance suite in
`contract/fixtures` is a separate Go module.

### Core Dependencies

```text
module github.com/procrastivity/wip-server

go 1.27

toolchain go1.27.4

require (
	github.com/procrastivity/wip-sync v0.0.0-20261204205138-6eb2453f5d49
	go.laravel.com v0.1.1
	golang.org/x/sys v0.50.0
)
```

---

## Dependency Rationale

### Runtime

| Package | Purpose |
|---|---|
| **github.com/procrastivity/wip-sync** | The shared foundation: storage assembly, embedded migrations and the HTTP API handler. It is private; build with `GOPRIVATE=github.com/procrastivity/wip-sync`. |
| **go.laravel.com** | The HTTP application: routing, middleware, trusted proxies and trusted hosts |
| **golang.org/x/sys** | Unix peer credentials for the operator socket on macOS; Linux uses the standard `syscall` package |
| **modernc.org/sqlite** (indirect) | SQLite without cgo |

---

## Project Structure

```text
cmd/wip-server/      the executable's entry point
internal/server/     command line, state directory, HTTP app, operator socket, upgrade
contract/            the compatibility contract, inventories and conformance suite
deploy/xcind/        the undeployed private Xcind/Traefik profile
scripts/             qualification scripts
flake.nix, .envrc    the Nix dev shell
```

---

## Testing Strategy

### Unit Tests

`internal/server/server_test.go` holds the server's Go tests; run them with
`go test ./...`.

### Integration Tests

The `scripts/qualify-*` scripts and the `contract/fixtures` conformance suite
run real executables against disposable state. See
[Qualification](../reference/qualification.md).

---

## Related Documents

- [Wip Server vision](../product/vision.md)
- [Wip Server overview](../architecture/overview.md)
- [Qualification](../reference/qualification.md)
