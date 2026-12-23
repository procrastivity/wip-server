# Operator administration

**Date**: 2026-12-23

**Status**: implemented

---

## Overview

The operator administers accounts, organizations, members, Repos and publishers
with `wip-server operator`. The command talks to the running server over an
owner-private Unix socket. There is no public operator HTTP endpoint.

**Related Documents**:

- [Server state lifecycle](server-state-lifecycle.md)
- [Wip Server CLI](../reference/cli.md)
- [Administer Wip Server](../../docs/guides/administer-server.md)
- The administration boundary of the
  [public compatibility profile](../../contract/profile/public-profile.md#10-administration-boundary)

---

## Behavior

### Operator socket

While `serve` owns the state directory, the same executable also exposes an
owner-private Unix socket at `operator.sock` inside that state directory.
Operator commands connect to that live socket; they do not open or mutate the
SQLite database independently.

The serving process verifies the Unix peer owner and the instance identity before
dispatching any operation, and the CLI validates the owner-private `instance`
file and the owner-owned socket. A stale owner-owned socket is replaced only
after connection refusal. Arbitrary files, wrong-owner endpoints, active
endpoints and mismatched instance identities are refused rather than unlinked or
used.

### Passwords

Passwords are never command arguments. `--password-file` names an owner-private
regular file (mode `0600`, not a symlink); a trailing newline (CR/LF) is
permitted.

### Access model

Accounts receive personal organizations. Shared organizations have explicit
owner/member access; current membership governs access, and removing the last
owner is refused.

### Command families

The families are `account list/create/reset-password`,
`organization list/create/update`, `member list/provision/set/remove`,
`repo list/create/update` and `publisher list/revoke/restore`.

### Target selection

Account, organization and Repo selectors use precise numeric IDs, emails, ULIDs
or slugs. Select exact accounts, organizations and Repos: a selector may be
omitted only when exactly one eligible target is visible; otherwise the command
refuses before mutation instead of guessing the first match. Responses report
the resolved account, organization and Repo target for state-changing
operations.

### Publishers

`publisher list` shows registration ownership and revocation state. Publisher
revoke and restore require the exact retained `--publisher` UUID and accept the
same `--account`, `--organization` and `--repo` selectors.

Revocation uses the selected registration owner or organization owner.
Restoration is explicit, trusted operator administration, not routine
registration: it preserves the original publisher owner and publications, and
routine registration never restores a revoked publisher. Eligible organization
members can still read already accepted history; revocation cannot claw back or
erase bytes already downloaded by a client.

### Remote administration

The same executable can be invoked through ordinary SSH on the Server host. The
remote path, state directory and password-file path are interpreted on the
Server host. SSH provides transport security and host authentication; the Unix
operator socket remains local and owner-private.
