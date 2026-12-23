# Wip Server CLI

**Date**: 2026-12-23

---

## Synopsis

```text
wip-server init|serve|upgrade|operator [--state-dir PATH] [options]
```

`wip-server help`, `--help` and `-h` print the usage line.

---

## Global Options

| Option | Short | Description | Default |
|--------|-------|-------------|---------|
| `--state-dir PATH` | - | Private state directory | See [Environment Variables](#environment-variables) |

A relative `--state-dir` resolves to an absolute path.

---

## Commands

### `init`

Initialize an empty, owner-private state directory and store the hosting
settings. See [Server state lifecycle](../specs/server-state-lifecycle.md#initialize).

**Usage**:

```text
wip-server init [--state-dir PATH] [--listen-host HOST] [--listen-port PORT]
                [--external-url URL] [--trusted-proxy IP|CIDR]...
```

**Options**:

| Option | Short | Description | Default |
|--------|-------|-------------|---------|
| `--listen-host` | - | Backend HTTP listen host stored at initialization | `127.0.0.1` |
| `--listen-port` | - | Backend HTTP listen port stored at initialization | `8790` |
| `--external-url` | - | External `http` or `https` scheme and authority only, such as `https://wip-server.example.com` | `http://` with the listen host and port; `0.0.0.0` and `::` become `127.0.0.1` |
| `--trusted-proxy` | - | Proxy IP or CIDR allowed to supply forwarded headers; repeatable | none |

---

### `serve`

Serve initialized state: the HTTP listener and the operator socket. See
[Server state lifecycle](../specs/server-state-lifecycle.md#serve).

**Usage**:

```text
wip-server serve [--state-dir PATH]
```

---

### `upgrade`

Apply pending embedded migrations to stopped existing state. Take a stopped
backup first. See [Server state lifecycle](../specs/server-state-lifecycle.md#upgrade).

**Usage**:

```text
wip-server upgrade [--state-dir PATH]
```

---

### `operator`

Run one administration operation against the live server through its operator
socket. The command prints its JSON response on standard output. See
[Operator administration](../specs/operator-administration.md).

**Usage**:

```text
wip-server operator [--state-dir PATH] <family> <action> [options]
```

**Arguments**:

| Family | Actions | Required options |
|---|---|---|
| `account` | `list`, `create`, `reset-password` | `create`: `--name`, `--email`, `--password-file`; `reset-password`: `--password-file` |
| `organization` | `list`, `create`, `update` | `create`: `--name`, `--slug`; `update`: `--name` |
| `member` | `list`, `provision`, `set`, `remove` | `provision`, `set`: `--role owner` or `member` |
| `repo` | `list`, `create`, `update` | `create`: `--name`, `--slug`; `update`: `--name`, `--remote-url` or `--clear-remote` |
| `publisher` | `list`, `revoke`, `restore` | `revoke`, `restore`: `--publisher` |

**Options**:

| Option | Short | Description | Default |
|--------|-------|-------------|---------|
| `--account` | - | Account email or numeric ID; omitted only when exactly one account exists | - |
| `--organization` | - | Organization ULID or slug; omitted only when exactly one is visible | - |
| `--repo` | - | Repo ULID or slug; omitted only when exactly one is visible | - |
| `--member` | - | Member account email or numeric ID | - |
| `--name` | - | Display name | - |
| `--email` | - | Account email | - |
| `--slug` | - | URL slug | - |
| `--role` | - | Membership role: `owner` or `member` | `member` |
| `--remote-url` | - | Normalized remote URL | - |
| `--clear-remote` | - | Clear the Repo remote URL | `false` |
| `--creation-key` | - | Exact Repo creation UUID | generated |
| `--password-file` | - | Owner-private regular file containing the password | - |
| `--publisher` | - | Exact retained publisher UUID | - |

**Examples**:

```sh
wip-server operator --state-dir "$STATE" account create --name 'Ada Example' \
  --email ada@example.test --password-file /private/password
wip-server operator --state-dir "$STATE" organization list --account ada@example.test
```

---

## Environment Variables

| Variable | Description | Default | Equivalent Option |
|---|---|---|---|
| `WIP_SERVER_STATE_DIR` | State directory when `--state-dir` is empty | - | `--state-dir` |
| `XDG_STATE_HOME` | When neither is set, the state directory is `$XDG_STATE_HOME/wip-server` | `~/.local/state`, so `~/.local/state/wip-server` | - |

---

## Exit Codes

| Code | Meaning |
|------|---------|
| `0` | Success, or a help request |
| `1` | The command failed; the error is on standard error |
| `2` | No command, or an unknown command |

---

## See Also

- [Install and run Wip Server](../../docs/getting-started/install-and-run.md)
- [Administer Wip Server](../../docs/guides/administer-server.md)
- [Qualification](qualification.md)
