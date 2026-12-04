# Operating Wip Server

Server runs as one owner process with local SQLite storage, embedded migrations
and BLOB bytes. A source checkout, Node, PHP, SMTP, external database and service
manager are not runtime dependencies. This guide does not authorize deployment
or moving an existing client's Cloud association. Use a fresh disposable instance
and isolated clients to evaluate a new installation first.

## Install and initialize

Build the pinned source, or obtain an independently verified executable for the
actual OS and CPU. Cross-compilation alone does not qualify that target. Build
with Go 1.27.4 and `CGO_ENABLED=0`. The current private shared dependency requires
normal Git access and invocation-scoped
`GOPRIVATE=github.com/procrastivity/wip-sync` when building from source. Check the
recorded revision, dependency identity and SHA-256 before installation; no release
asset or universal platform qualification is implied by these instructions.

Install versioned executables separately from state. Do not replace an executable
in place while it is running. Choose short absolute paths owned by the service
user. The Unix operator socket is always `<state-dir>/operator.sock`; there is no
socket-directory override. Stay below the host's Unix socket path-length limit
(a full path below 100 bytes is a portable conservative choice), and verify live
operator access on the actual host. A runtime directory setting in a service unit
does not move this socket.

The examples below use shell variables set to your chosen **new** paths and port.
Do not point `STATE` at normal Wip client data or an existing installation.

```sh
umask 077
BIN=/absolute/path/to/versioned/wip-server
STATE=/absolute/path/to/new-private-state
PORT=18991
"$BIN" init --state-dir "$STATE" --listen-host 127.0.0.1 \
  --listen-port "$PORT" --external-url "http://127.0.0.1:$PORT"
"$BIN" serve --state-dir "$STATE"
```

`init` requires empty state and refuses overwrite. `serve` requires initialized,
compatible state; it does not initialize or migrate missing schema. Settings are
stored in SQLite at initialization. `--external-url` is not a binding control:
`--listen-host` and `--listen-port` determine the real listener. A second owner
of the same state is refused. Check `/health` and actual listener addresses; health
does not prove synchronized histories. SIGTERM drains in-flight work before
closing SQLite and removing the live socket. Wait for the process to exit.

For supervision, use an absolute `ExecStart` ending in `serve --state-dir ...`,
the same service user and `UMask=0077`. A user-systemd unit or another supervisor
is optional; installation, daemon reload, start and boot/login enablement are
separate operator choices. Avoid automatic restarts during backup or recovery.

## Private administration and clients

Use the same binary and exact state path while Server is running:

```sh
"$BIN" operator --state-dir "$STATE" account list
"$BIN" operator --state-dir "$STATE" account create --name 'Trial Owner' \
  --email owner@example.test --password-file /absolute/private/password
"$BIN" operator --state-dir "$STATE" organization list --account owner@example.test
```

Prepare the password file using an editor or protected prompt, not a password in
process arguments or shell history. It must be an owner-private regular file
(`0600`, not a symlink); trailing CR/LF is allowed. Remove the file when no longer
needed. Never publish state, credentials, raw source payloads or authentication
headers in diagnostic reports. The state and backups contain password hashes,
session material and exact user content and must remain private.

Accounts receive personal organizations. Shared organizations have explicit
owner/member access; current membership governs access, and removing the last
owner is refused. Use `organization create`, `member provision/set/remove`,
`repo create/update` and `publisher list/revoke/restore` through `operator`.
Select exact accounts, organizations and Repos; omission works only when exactly
one eligible target exists. Publisher restoration is explicit trusted operator
administration, not routine registration. Revocation cannot erase bytes already
downloaded by a client. There is no public operator HTTP endpoint.

Remote administration runs the same command over verified SSH, with paths on the
Server host. For remote clients, a verified SSH tunnel can carry loopback HTTP:

```sh
ssh -N -o ExitOnForwardFailure=yes \
  -L 127.0.0.1:18991:127.0.0.1:18991 user@verified-server
```

Verify host identity, authentication, forwarding policy and both port bindings.
Keep the client URL stable across restarts; a tunnel command here is not evidence
of any particular host's reachability. Plain HTTP does not encrypt data or
credentials. Direct HTTP is supported, but assess exposure; prefer a secure
tunnel or correctly configured HTTPS ingress where appropriate. Without explicit
trusted proxies, forwarded scheme/host headers are ignored. See
`deploy/xcind/README.md` for the deferred proxy profile; public TLS/Xcind and direct
Server TLS are not qualified by local HTTP tests.

Test clients must have separate `HOME`, `XDG_CONFIG_HOME`, `XDG_DATA_HOME`,
`XDG_CACHE_HOME`, `WIP_DB_PATH` and checkouts, with a clean selected environment.
Do not borrow normal Cloud credentials or bindings. Use supported client login,
create-and-pair/manual pair, explicit sync and foreground watch. Received source
and cursor commit before dependency fetching; one `sync run` can leave a newly
received spilled group pending until another pass. Compare exact histories and
content, not only health, counters or command exit status.

## Back up complete stopped state

1. Stop client writers/watchers and ingress. Stop the supervisor from restarting
   Server, send SIGTERM and wait for successful exit. Check no process owns the
   state. Keep all original state untouched until a backup is verified.
2. Copy the **whole state directory** to a new owner-private location, preserving
   permissions. It contains `wip-server.sqlite`, the runtime identity `instance`,
   `owner.lock` and any SQLite WAL/SHM files still present. The durable settings and
   authentication state are in SQLite. Do not discard a WAL on the assumption
   that the main database is complete. An unlocked leftover lock file is normal.
3. Check the copied database's `PRAGMA integrity_check` and compare a manifest of
   file sizes/hashes. Keep the backup immutable and validate a separate working
   copy if a tool might write/checkpoint it. Test restoration in an isolated
   directory with no normal clients or ingress. Compare runtime identity,
   settings, accounts/access, immutable source/feed positions and exact BLOB bytes.
4. Retain a protected copy and the binary/dependency revision that reads it.
   Restart the original only after the backup is verified and ordinary
   authorization still holds.

For stopped state, an ordinary recursive copy preserving modes is sufficient:

```sh
test ! -e "$BACKUP" && cp -a "$STATE" "$BACKUP"
```

Set `BACKUP` explicitly to a new private path first. The `test` failure must stop
the operation; do not run the copy after a failed precondition. Never use a bare
copy of a live `.sqlite` file as a backup. Client sync is not a Server backup.
SIGKILL/process interruption is not a physical power-loss durability guarantee.

## Restore is a distributed recovery decision

**Do not reopen an older snapshot behind the same endpoint with newer clients.**
Restoration preserves snapshot-time state only. Newer acknowledged publications
can be absent while their clients consider them uploaded; newer cursors can be
ahead of the restored feed. Routine sync does not rewind those cursors or replay
acknowledged exports automatically. Never clear cursors, regenerate source bytes,
rotate publisher identities or re-pair bindings to conceal that disagreement.

An older backup can also resurrect removed memberships, revoked publisher
registrations, old passwords, sessions and bearer tokens. Keep ingress and client
writers off. Restore into a new isolated directory, verify exact snapshot data
and retain the newest service/client evidence before any recovery changes.
Reconcile accepted source identities/bytes, sequence positions and missing blobs
against newer client receipt/export evidence explicitly. Prefer recovery of the
newest complete service state when available. There is no automatic distributed
rollback/reconstruction tool or seamless Cloud-to-Server migration promise.

Before accepting any clients, reconcile membership/publisher access and reset
passwords/revoke potentially resurrected credentials. If uncertain, invalidate
**all restored sessions/tokens**, not only the account known to have changed.
With network ingress blocked, start the restored Server solely for its private
operator socket, enumerate `account list`, and invoke for every restored account:

```sh
"$BIN" operator --state-dir "$STATE" account reset-password \
  --account exact-account@example.test --password-file /absolute/private/new-password
```

This preserves account/organization/Repo identity and membership while invalidating
that account's sessions and tokens. Use distinct secure passwords in real use,
then authenticate clients anew without changing retained bindings. Restored access
must be reviewed separately; resetting passwords does not remove membership.
Only reopen ingress after the history/access reconciliation has been reviewed.
These are mandatory recovery procedure checks, not an automatic rollback detector
in `serve`; a healthy process cannot determine whether clients are ahead.

## Upgrade and rollback boundary

Stop ingress/writers and Server, take and verify the complete stopped backup, and
test the exact candidate executable on a populated disposable copy before
changing the installed executable. Compare identity/settings, accounts/access,
publication retry keys/feed positions, source bytes and BLOB bytes before and
after. Refusal of incompatible/incomplete schema must not create a replacement
database. Do not use `init` to repair or upgrade populated state.

Current `serve` requires every embedded shared migration to be recorded. Apply
pending migrations explicitly, with the serving process stopped:

```sh
"$BIN" upgrade --state-dir "$STATE"
```

`upgrade` acquires the existing exclusive state lock, validates runtime metadata
and identity, and accepts only a known migration prefix. It opens no listener and
does not initialize missing state. Repeating it on current state applies zero
migrations. Incompatible versions, unknown/non-prefix migration records and a
mismatched instance sidecar are refused before migration. A failed migration
rolls back that migration, but **earlier migrations can remain committed**; keep
ingress off, preserve failure evidence and recover a separate working directory
from the stopped backup before retrying a corrected executable.

Do not assume swapping an older binary back after new-format writes is a safe
downgrade. Follow only an upgrade path qualified for the exact old/new versions;
otherwise retain the stopped original and treat the upgrade as blocked. Restore
a complete pre-upgrade backup only while clients and ingress remain off, and
account for any acknowledgements/access changes after that backup using the
recovery procedure above.

## Teardown and evidence limits

Stop isolated writers/tunnels and the exact Server/supervisor. Verify the listener
and private socket have closed. Remove only explicitly selected disposable state,
unit and versioned executable after retaining required private evidence; normal
Wip data/configuration is not a teardown target. Deleting a Repo through the API
does not erase local client work or guarantee SQLite file shrinkage.

Resource measurements are hardware/workload-specific, not quotas, SLAs or general
capacity guarantees. Preserve exact 32 MiB blob acceptance. Record native,
translated/emulated and build-only target evidence separately. PostgreSQL, Go
Cloud, public TLS/Xcind, direct TLS and physical power-loss qualification remain
outside the local SQLite/HTTP evidence.
