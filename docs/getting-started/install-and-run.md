# Install and run Wip Server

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

For every command and flag, see the [CLI reference](../../engineering/reference/cli.md).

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

`init` refuses a state directory that is not empty, and `serve` refuses state
that `init` did not create. `--listen-host` and `--listen-port` set the real
listener; `--external-url` does not. Check `/health` and the actual listener
addresses; health does not prove synchronized histories. To stop the server, send
SIGTERM and wait for the process to exit. The
[server state lifecycle](../../engineering/specs/server-state-lifecycle.md) gives
the full rules.

For supervision, use an absolute `ExecStart` ending in `serve --state-dir ...`,
the same service user and `UMask=0077`. A user-systemd unit or another supervisor
is optional; installation, daemon reload, start and boot/login enablement are
separate operator choices. Avoid automatic restarts during backup or recovery.

Next, [administer the server](../guides/administer-server.md) to create the first
account.
