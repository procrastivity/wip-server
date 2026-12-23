# Server state lifecycle

`init` requires empty state and refuses overwrite. `serve` requires initialized,
compatible state; it does not initialize or migrate missing schema. Settings are
stored in SQLite at initialization. `--external-url` is not a binding control:
`--listen-host` and `--listen-port` determine the real listener. A second owner
of the same state is refused. Check `/health` and actual listener addresses; health
does not prove synchronized histories. SIGTERM drains in-flight work before
closing SQLite and removing the live socket. Wait for the process to exit.

`upgrade` acquires the existing exclusive state lock, validates runtime metadata
and identity, and accepts only a known migration prefix. It opens no listener and
does not initialize missing state. Repeating it on current state applies zero
migrations. Incompatible versions, unknown/non-prefix migration records and a
mismatched instance sidecar are refused before migration. A failed migration
rolls back that migration, but **earlier migrations can remain committed**; keep
ingress off, preserve failure evidence and recover a separate working directory
from the stopped backup before retrying a corrected executable.
