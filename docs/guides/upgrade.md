# Upgrade Wip Server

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

The [server state lifecycle](../../engineering/specs/server-state-lifecycle.md#upgrade)
defines what `upgrade` checks and refuses.

## Rollback boundary

Do not assume swapping an older binary back after new-format writes is a safe
downgrade. Follow only an upgrade path qualified for the exact old/new versions;
otherwise retain the stopped original and treat the upgrade as blocked. Restore
a complete pre-upgrade backup only while clients and ingress remain off, and
account for any acknowledgements/access changes after that backup using the
[restore procedure](restore-from-backup.md).
