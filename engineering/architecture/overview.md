# Wip Server overview

**Date**: 2026-12-23

**Status**: draft

---

## System Context

### Overview

Wip Server is one Go executable, `wip-server`, that an operator runs on their own
host. Unchanged Wip clients talk to it over HTTP, as they would talk to Wip
Cloud. The operator administers it through the same executable, locally or over
SSH. All state lives in one owner-private state directory.

### Context Diagram

```text
 Wip client ──HTTP(S)──▶ [reverse proxy, optional] ──HTTP──▶ wip-server serve
                                                                 │
 Operator ──local shell or SSH──▶ wip-server operator ──Unix socket┘
                                                                 │
                                                        state directory (SQLite)
```

### External Dependencies

| System | Purpose | Protocol |
|---|---|---|
| Wip client | Signs in, pairs, publishes and reads sources and blobs | HTTP, under the [public compatibility profile](../../contract/profile/public-profile.md) |
| Reverse proxy (optional) | Terminates HTTPS and forwards to the backend | HTTP with forwarded headers from a [trusted proxy](../specs/http-exposure.md) |
| SSH (optional) | Carries remote administration and client tunnels | SSH |

---

## Containers

### Container Diagram

```text
┌──────────── wip-server serve (one owner process) ────────────┐
│ HTTP application (go.laravel.com)   Operator socket listener │
│              └──────── wip-sync shared foundation ───────────┘
│                                │                             │
└────────────────────────────────┼─────────────────────────────┘
                                 ▼
                  <state-dir>/wip-server.sqlite
```

### Container Descriptions

| Container | Technology | Purpose |
|---|---|---|
| `wip-server serve` | Go, `go.laravel.com` | Serves `/health`, the session auth routes and `/api/*`, and the operator socket |
| `wip-server operator` | Go | Sends one administration operation to the live socket and prints the JSON response |
| `wip-server init` / `upgrade` | Go | Create the state directory; apply embedded migrations to stopped state |
| State directory | SQLite and owner-private files | Holds settings, accounts, access, sources, the feed and BLOB bytes ([lifecycle](../specs/server-state-lifecycle.md)) |

---

## Key Components

`cmd/wip-server` only calls `internal/server`, which owns the command line, the
state directory and the transports. The shared foundation from
`github.com/procrastivity/wip-sync/shared` owns storage, migrations and the API
behavior that both HTTP and the operator socket use.

### Server Components

| Component | Purpose |
|---|---|
| `internal/server/cli.go` | Command dispatch, `init` and `serve` flags, exit codes |
| `internal/server/settings.go`, `state.go` | Hosting settings and state directory resolution |
| `internal/server/app.go` | State checks, HTTP routes, health and trusted-proxy middleware |
| `internal/server/operator.go`, `operator_cli.go`, `peer_*.go` | Operator socket, peer-owner checks and the `operator` command |
| `internal/server/upgrade.go` | The `upgrade` command |
| `contract/fixtures` | The black-box conformance suite and its Cloud and Server adapters ([design](../../contract/conformance/setup-and-evidence.md)) |
| `deploy/xcind` | The undeployed [private Xcind/Traefik profile](../../deploy/xcind/README.md) |

---

## Communication Patterns

### Internal Communication

| From | To | Method | Purpose |
|---|---|---|---|
| `wip-server operator` | `wip-server serve` | Owner-private Unix socket `operator.sock` | [Operator administration](../specs/operator-administration.md) |
| HTTP application, operator socket | Shared foundation | In process | One storage and API implementation for both |

### External Communication

| Direction | Endpoint | Purpose |
|---|---|---|
| Inbound | `/health` | Runtime readiness and capabilities |
| Inbound | `/sanctum/csrf-cookie`, `/login`, `/logout`, `/user/confirm-password`, `/tokens` | Session sign-in and token issuance |
| Inbound | `/api/*` | Identity, discovery, Repos, publication, the feed and blobs |

---

## Cross-Cutting Concerns

### Security

Clients authenticate with passwords and bearer tokens under the profile. The
operator socket, the `instance` file and the state directory are owner-private,
and the server checks the socket peer's owner. Forwarded headers count only from
configured trusted proxies. See [HTTP exposure](../specs/http-exposure.md).

### Logging & Observability

TODO: describe what the server logs. `/health` reports readiness and
capabilities.

### Error Handling

Commands refuse unexpected state instead of repairing it, and exit non-zero with
the error on standard error. See [Server state lifecycle](../specs/server-state-lifecycle.md).

---

## Related Documents

- [Wip Server vision](../product/vision.md)
- [Synchronization and Repo deletion](../specs/synchronization.md)
- [Tech stack](../implementation/tech-stack.md)
