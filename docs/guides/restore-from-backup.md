# Restore from a backup

Restoring is a distributed recovery decision, not a file copy.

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
