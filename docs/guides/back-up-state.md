# Back up complete stopped state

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
