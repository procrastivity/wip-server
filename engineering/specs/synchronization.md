# Synchronization and Repo deletion

**Date**: 2026-12-23

**Status**: implemented

---

## Overview

The unchanged Wip client pairs a local Repo with a server Repo, publishes
immutable sources with their blobs, and reads the Repo's feed. The client can
also ask the server to delete one Repo. The wire contract for both is the
[public compatibility profile](../../contract/profile/public-profile.md); this page
states how Wip Server and the client behave around it.

**Related Documents**:

- [Public compatibility profile](../../contract/profile/public-profile.md)
- [Operator administration](operator-administration.md)
- [Wip Server overview](../architecture/overview.md)

---

## Behavior

### Pairing and publication

Pairing is explicit; Git remotes never silently select a destination. Required
blobs upload before source publication. Incoming exact source evidence and cursor
commit before fetching dependencies or applying them.

### Sync passes

Explicit client `sync run` performs one pass: a newly received spilled-content
group may wait for the next pass. `sync watch` and `sync run --all` perform
progress-bounded catch-up. Missing bytes remain pending; transport failures
preserve evidence for retry.

### Blob storage

Blob bytes and metadata share a SQLite transaction, with exact 32 MiB acceptance
and verified reads.

### Repo deletion

The client's
`plumbing sync repo delete --connection NAME --org ORG_ID --server-repo REPO_ID --dry-run`
requests an online owner-authorized preview. Remove `--dry-run` to confirm
deletion (or use `--yes`).

Only the exact selected Repo's sources, publishers, BLOB metadata and bytes and
Repo row are deleted, atomically; unrelated Repos and local client work and
bindings remain. Preview counts are informational, not a reservation; current
credentials and ownership are checked again at deletion.

Success is an empty `204`. No tombstone, recreation or slug-retarget protocol is
implied. SQLite reuses freed pages; deletion does not promise file shrinkage or
automatic VACUUM.

---

## Edge Cases

### Uncertain deletion outcome

- **Scenario**: the transport fails, so the client does not know whether the
  deletion happened.
- **Behavior**: the client must reconcile using that same retained target.
- **Rationale**: a subsequent `404` means absent **or inaccessible**, not
  confirmed deletion; privileged inspection may be needed.
