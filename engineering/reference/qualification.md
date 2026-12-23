# Qualification

**Date**: 2026-12-23

This page lists how to build Wip Server for development and the scripts that
qualify it, and what their evidence does and does not cover. Platform and runtime
claims require executed qualification; cross-builds alone are not runtime passes.

---

## Build

Build the standalone executable from a checkout:

```sh
CGO_ENABLED=0 GOTOOLCHAIN=go1.27.4 go build -o dist/wip-server ./cmd/wip-server
```

The private shared module `github.com/procrastivity/wip-sync` needs normal Git
access and `GOPRIVATE=github.com/procrastivity/wip-sync`.

The Nix flake's dev shell (loaded by direnv through `.envrc`) provides Go 1.27,
Python 3, SQLite, curl, jq, OpenSSL, OpenSSH, tar and gzip for the qualification
scripts. It sets `GOTOOLCHAIN=local`, so `go` never downloads another toolchain,
and sets `GOPRIVATE` for the shared module.

---

## Qualification scripts

The repository carries focused disposable-state qualification scripts rather than
a broad conformance platform. Missing prerequisites fail rather than skip.

| Script | What it exercises | Variables |
|---|---|---|
| `scripts/qualify-runtime.sh` | The private runtime, storage and drain controls | `WIP_SERVER_QUAL_BASE` |
| `scripts/qualify-operator-foundation.sh` | Owner-private live administration, including local SSH transport | `WIP_SERVER_QUAL_BASE` |
| `scripts/qualify-operator-tenancy.sh` | Credential, tenancy and target safety | `WIP_SERVER_QUAL_BASE` |
| `scripts/qualify-compiled-client.py` | The real Server and the real Wip client: password login, numeric identity pinning, paginated discovery, bearer and session controls, operator recovery, and foundation Repo creation and replay against a disposable loopback Server | `WIP_CLIENT_CHECKOUT` selects the client checkout |
| `scripts/qualify-sync.py` | Create-and-pair through synchronization (see below) | `WIP_SERVER_BINARY`, `WIP_CLIENT_BINARY`, `WIP_SERVER_QUAL_BASE`, all required |
| `scripts/qualify-conformance.py` | The shared lifecycle conformance journey against both Server and Cloud (see below) | See the [fixtures README](../../contract/fixtures/README.md#current-lifecycle-and-priority-conformance) |
| `scripts/qualify-blobs.py` | Blob storage on the actual source-free executable with disposable SQLite, without publishers or the feed | `WIP_SERVER_QUAL_BASE` |
| `scripts/qualify-upgrade.py` | `upgrade` with real historical binaries on private state; no client runs | `WIP_SERVER_QUAL_BASE`, `WIP_SYNC_CHECKOUT` |
| `scripts/qualify-load.py` | Isolated mixed load; its bounds are experimental inputs, not product quotas | `WIP_SERVER_BINARY` (optional; otherwise it builds the checkout) |
| `scripts/qualify-race-regressions.sh` | Process-level race regressions against an original-behavior control: competing `init` runs produce exactly one success without overwriting the persisted identity, and a database that disappears under `serve` fails without a replacement database | `WIP_SERVER_QUAL_BASE` |
| `scripts/qualify-traefik-proxy.sh` | A pinned real Traefik binary with a disposable test-CA certificate in front of a loopback backend that trusts only the proxy peer: spoofed forwarded headers are ignored or overwritten, and external HTTPS reaches the backend. This is not Xcind qualification. | `WIP_SERVER_QUAL_BASE` |

### Synchronization qualification

`scripts/qualify-sync.py` extends the foundation qualification through complete
terminal create-and-pair (including lost-response recovery), independent manual
pairing, asymmetric inline and spilled history, exact sources and bytes,
dependency loss, interruption and restart, foreground watch, revocation, and
owner-only scoped deletion.

It uses synthetic isolated client homes, config, credentials, stores and
checkouts, and source-free Server state on loopback. A forwarding fault proxy
drops, truncates and holds real responses; it does not implement substitute APIs.
Failed evidence is retained. Product history is authored through real client
verbs; only missing-blob storage corruption is injected directly into disposable
Server state.

### Lifecycle conformance

`scripts/qualify-conformance.py` runs the same current-client lifecycle and order
assertions against **both** a fresh Server and a fresh local Cloud, using the
adapter-based [`contract/fixtures`](../../contract/fixtures/README.md) module.
Backend setup stays in the adapters; the shared journey uses actual isolated
client homes and the public API. It includes both publication orders, a later
cross-client lifecycle round, committed-but-lost acknowledgement replay, and a
third empty store reconstructing exact final state and inline and spilled bytes.

This is bounded compatibility evidence, not a claim that the historical v1
profile or every Cloud regression has been qualified. Open gaps in the harness
are in [Conformance harness gaps](../implementation/conformance-harness-gaps.md).

---

## Evidence limits

Resource measurements are hardware- and workload-specific, not quotas, SLAs or
general capacity guarantees. Preserve exact 32 MiB blob acceptance. Record
native, translated/emulated and build-only target evidence separately.
PostgreSQL, Go Cloud, public TLS/Xcind, direct TLS and physical power-loss
qualification remain outside the local SQLite/HTTP evidence.
