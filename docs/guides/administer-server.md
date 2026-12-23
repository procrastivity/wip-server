# Administer Wip Server

Operator commands reach the running server through its owner-private socket. The
[operator administration spec](../../engineering/specs/operator-administration.md)
defines the access model, and the
[CLI reference](../../engineering/reference/cli.md) lists every command.

## Create accounts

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

## Manage organizations, members, Repos and publishers

Accounts receive personal organizations. Add shared organizations, members,
Repos and publisher changes with `organization create`,
`member provision/set/remove`, `repo create/update` and
`publisher list/revoke/restore`. Name the exact account, organization and Repo;
a command picks a target for you only when exactly one eligible target exists.
Revoking a publisher cannot erase bytes that a client already downloaded.

## Administer over SSH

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

## Connect isolated test clients

Test clients must have separate `HOME`, `XDG_CONFIG_HOME`, `XDG_DATA_HOME`,
`XDG_CACHE_HOME`, `WIP_DB_PATH` and checkouts, with a clean selected environment.
Do not borrow normal Cloud credentials or bindings. Use supported client login,
create-and-pair/manual pair, explicit sync and foreground watch. Received source
and cursor commit before dependency fetching; one `sync run` can leave a newly
received spilled group pending until another pass. Compare exact histories and
content, not only health, counters or command exit status.
