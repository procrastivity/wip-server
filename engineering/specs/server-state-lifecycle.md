# Server state lifecycle

**Date**: 2026-12-23

**Status**: implemented

---

## Overview

Wip Server keeps all of its state in one owner-private state directory. Three
commands act on it: `init` creates it, `serve` runs it, and `upgrade` migrates
it. None of them silently creates, repairs or migrates state that another
command owns.

**Related Documents**:

- [Wip Server overview](../architecture/overview.md)
- [Operator administration](operator-administration.md)
- [Wip Server CLI](../reference/cli.md)
- Operator guides: [install and run](../../docs/getting-started/install-and-run.md),
  [back up](../../docs/guides/back-up-state.md),
  [restore](../../docs/guides/restore-from-backup.md) and
  [upgrade](../../docs/guides/upgrade.md)

---

## State directory

The state directory holds:

| Entry | Contents |
|---|---|
| `wip-server.sqlite` | The database: hosting settings, authentication state, accounts and access, sources, the feed and BLOB bytes. SQLite WAL and SHM files can sit beside it. |
| `instance` | The owner-private runtime identity sidecar |
| `owner.lock` | The exclusive ownership lock. An unlocked leftover lock file is normal. |
| `operator.sock` | The live operator socket, present only while `serve` runs |

The operator socket is always `<state-dir>/operator.sock`; there is no
socket-directory override, and a runtime directory setting in a service unit does
not move it. The full socket path must stay below the host's Unix socket
path-length limit.

---

## Behavior

### Initialize

`init` requires empty state and refuses overwrite: the state directory must be
empty, and a repeated initialization refuses to overwrite it. Settings are stored
in SQLite at initialization.

`--external-url` is not a binding control: `--listen-host` and `--listen-port`
determine the real listener. The `--external-url` authority is the externally
correct scheme and host used in runtime URLs and health evidence.

### Serve

`serve` requires initialized, compatible state; it reads the hosting settings
that `init` stored and does not initialize, silently create or migrate missing
state or schema. Current `serve` requires every embedded shared migration to be
recorded, and it never migrates automatically. A second owner of the same state
is refused.

SIGTERM drains in-flight work before closing SQLite and removing the live socket.

### Health

Runtime health is available at `/health`. It reports the runtime identity, the
schema version and the runtime storage, synchronization, authentication and
operator socket capabilities. It returns `200` when runtime storage is ready and
`503` when it is not. Health is not a claim that a client's histories have
converged.

### Upgrade

`upgrade` explicitly applies pending embedded migrations to supported existing
state, with the serving process stopped.

`upgrade` acquires the existing exclusive state lock, validates runtime metadata
and identity, and accepts only a known migration prefix. It opens no listener and
does not initialize missing state. Repeating it on current state applies zero
migrations. An active owner, incompatible versions, unknown/non-prefix migration
records and a mismatched instance sidecar are refused before migration.

Migrations commit individually. A failed migration rolls back that migration,
but **earlier migrations can remain committed**; keep ingress off, preserve
failure evidence and recover a separate working directory from the stopped backup
before retrying a corrected executable. Do not assume all-or-nothing rollback or
a safe binary downgrade.

---

## Edge Cases

### State from before operator support

- **Scenario**: valid state initialized before operator support has no
  `instance` sidecar.
- **Behavior**: after validating the existing database under the exclusive state
  lock, `serve` creates the missing owner-private `instance` sidecar from the
  stored runtime identity.
- **Rationale**: such state remains supported.

### Invalid sidecar or database

- **Scenario**: the `instance` sidecar exists but is invalid or does not match,
  or the database is missing or invalid.
- **Behavior**: `serve` refuses invalid or mismatched sidecars and does not
  overwrite them. Missing or invalid databases fail without replacement.
