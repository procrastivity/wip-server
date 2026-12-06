# wip-server

Wip Server is a standalone community server for the Wip client. It provides the private runtime, shared account/organization/Repo APIs, publisher registration and immutable source exchange, verified SQLite BLOB storage, and owner-private live operator administration. Password login, create-and-pair, manual pairing, one-pass sync and foreground watch use the existing client. Public signup/mail and hosted Cloud workflows are not provided.

See [Operating Wip Server](OPERATIONS.md) for standalone installation, private administration, stopped-state backups, older-snapshot recovery hazards and offline upgrades. Platform/runtime claims require executed qualification; cross-builds alone are not runtime passes.

## Runtime commands

Build the standalone executable from this checkout:

```sh
CGO_ENABLED=0 GOTOOLCHAIN=go1.27.4 go build -o dist/wip-server ./cmd/wip-server
```

Initialize owner-private state once. The state directory must be empty; repeated initialization refuses to overwrite it.

```sh
dist/wip-server init --state-dir /path/to/private-state   --listen-host 127.0.0.1 --listen-port 8790   --external-url http://127.0.0.1:8790
```

Serve the initialized state:

```sh
dist/wip-server serve --state-dir /path/to/private-state
```

`serve` reads hosting settings stored by `init`; it does not silently create missing state. Runtime health is available at `/health` and reports runtime/authentication/operator/synchronization capabilities. Health is not a claim that a client's histories have converged.

Valid state initialized before operator support remains supported: after validating the existing database under the exclusive state lock, `serve` creates a missing owner-private `instance` sidecar from the stored runtime identity. Existing invalid or mismatched sidecars are refused, not overwritten. Missing or invalid databases still fail without replacement.

After stopping Server and taking a complete stopped-state backup, `wip-server upgrade --state-dir /path/to/private-state` explicitly applies pending embedded migrations to supported existing state. It refuses an active owner, incompatible runtime metadata or unknown/non-prefix migration lineage. `serve` never migrates automatically. Migrations commit individually; a failure may leave earlier migrations applied, so keep ingress off and recover from the backup rather than assuming all-or-nothing rollback or a safe binary downgrade.

## Owner-private live operator administration

While `serve` owns the state directory, the same executable also exposes an owner-private Unix socket at `operator.sock` inside that state directory. Operator commands connect to that live socket; they do not open or mutate the SQLite database independently. The serving process verifies the Unix peer owner and the instance identity before dispatching any operation, and the CLI validates the owner-private `instance` file and owner-owned socket. A stale owner-owned socket is replaced only after connection refusal; arbitrary files, wrong-owner endpoints, active endpoints, and mismatched instance identities are refused rather than unlinked or used.

Passwords are never command arguments. Use an owner-private regular file (mode `0600`, not a symlink) with a trailing newline permitted:

```sh
printf '%s\n' 'new password' > /private/password
chmod 600 /private/password

dist/wip-server operator --state-dir /path/to/private-state account create --name 'Ada Example' --email ada@example.test --password-file /private/password

dist/wip-server operator --state-dir /path/to/private-state account reset-password --account ada@example.test --password-file /private/password
```

Available families are `account list/create/reset-password`, `organization list/create/update`, `member list/provision/set/remove`, `repo list/create/update`, and `publisher list/revoke/restore`. Account, organization, and Repo selectors use precise numeric IDs, emails, ULIDs, or slugs. A selector may be omitted only when exactly one eligible target is visible; otherwise the command refuses before mutation instead of guessing the first match. Responses report the resolved account/organization/Repo target for state-changing operations.

Publisher revoke/restore requires the exact retained `--publisher` UUID and accepts the same `--account`, `--organization` and `--repo` selectors. `publisher list` shows registration ownership and revocation state. Revocation uses the selected registration owner or organization owner; restoration is a trusted private-operator action and preserves the original publisher owner and publications. Routine registration never restores a revoked publisher. Eligible organization members can still read already accepted history; revocation cannot claw back downloaded data.

## Synchronization and Repo deletion

Pairing is explicit; Git remotes never silently select a destination. Required blobs upload before source publication. Incoming exact source evidence and cursor commit before fetching dependencies or applying them. Explicit client `sync run` performs one pass: a newly received spilled-content group may wait for the next pass. `sync watch` and `sync run --all` perform progress-bounded catch-up. Missing bytes remain pending; transport failures preserve evidence for retry. Blob bytes and metadata share a SQLite transaction, with exact 32 MiB acceptance and verified reads.

The client's `plumbing sync repo delete --connection NAME --org ORG_ID --server-repo REPO_ID --dry-run` requests an online owner-authorized preview. Remove `--dry-run` to confirm deletion (or use `--yes`). Only the exact selected Repo's sources, publishers, BLOB metadata/bytes and Repo row are deleted, atomically; unrelated Repos and local client work/bindings remain. Preview counts are informational, not a reservation; current credentials and ownership are checked again at deletion. Success is an empty `204`, while an uncertain transport outcome must be reconciled using that same retained target. A subsequent `404` means absent **or inaccessible**, not confirmed deletion; privileged inspection may be needed. No tombstone/recreation/slug-retarget protocol is implied. SQLite reuses freed pages; deletion does not promise file shrinkage or automatic VACUUM.

The same executable can be invoked through ordinary SSH on the Server host; no public operator endpoint is exposed:

```sh
ssh server-host 'dist/wip-server operator --state-dir /path/to/private-state organization list --account ada@example.test'
```

The remote path, state directory, and password-file path are interpreted on the Server host. SSH transport security and host authentication are provided by SSH; the Unix operator socket remains local and owner-private.

## Direct HTTP operation

Direct HTTP is a supported initial operating and test path. It is plaintext: HTTP does not encrypt or authenticate transport, so operators should evaluate their network threat model before exposing a listener beyond loopback and use HTTPS, a reverse proxy, or another safer transport where appropriate. Direct HTTP support is operational flexibility, not assurance that any particular network is safe. The actual backend listener is the initialized `--listen-host`/`--listen-port` pair. The `--external-url` authority is the externally correct scheme/host used in runtime URLs and health evidence; it does not by itself change the listener. With no `--trusted-proxy`, forwarded scheme/host headers are ignored. When a reverse proxy is used, initialize with the exact proxy IP/CIDR as `--trusted-proxy` so only that boundary can supply forwarded headers; do not use a wildcard.

For an HTTPS reverse-proxy deployment, initialize with the deliberate external HTTPS authority and the specific trusted proxy boundary. Exact Docker/Xcind profile/network/certificate issuance and real public-TLS deployment qualification are deferred until a suitable Xcind environment is available; they are prerequisites before advertising that deployment profile. See `deploy/xcind/README.md` for the undeployed private Xcind/Traefik profile. Existing standalone Traefik/test-CA qualification is useful evidence, but it is not Xcind qualification.

## Qualification

The repository carries focused disposable-state qualification scripts rather than a broad conformance platform. `scripts/qualify-runtime.sh` preserves the private runtime/storage/drain controls, `scripts/qualify-operator-foundation.sh` exercises owner-private live administration including local SSH transport, `scripts/qualify-operator-tenancy.sh` exercises credential/tenancy/target safety, and `scripts/qualify-compiled-client.py` builds the real Server plus the real Wip client checkout and exercises password login, numeric identity pinning, paginated discovery, bearer/session controls, operator recovery, and foundation Repo creation/replay against a disposable loopback Server. `WIP_CLIENT_CHECKOUT` can select the client checkout; missing prerequisites fail rather than skip.

`scripts/qualify-sync.py` extends that foundation qualification through complete terminal create-and-pair (including lost-response recovery), independent manual pairing, asymmetric inline/spilled history, exact sources/bytes, dependency loss/interruption/restart, foreground watch, revocation and owner-only scoped deletion. Supply `WIP_SERVER_BINARY`, `WIP_CLIENT_BINARY` and `WIP_SERVER_QUAL_BASE` explicitly. It uses synthetic isolated client homes/config/credentials/stores/checkouts and source-free Server state on loopback. A forwarding fault proxy drops/truncates/holds real responses; it does not implement substitute APIs. Failed evidence is retained. Product history is authored through real client verbs; only missing-blob storage corruption is injected directly into disposable Server state. Operational backup/upgrade, public TLS/Xcind, load and four-platform qualification remain separate work.

`scripts/qualify-conformance.py` runs the same current-client lifecycle/order assertions against **both** a fresh Server and a fresh local Cloud, using the existing adapter-based `contract/fixtures` module. See [the current conformance invocation and scope](contract/fixtures/README.md#current-lifecycle-conformance). Backend setup stays in the adapters; the shared journey uses actual isolated client homes and the public API. It includes both publication orders, a later cross-client lifecycle round, committed-but-lost acknowledgement replay, and a third empty store reconstructing exact final state and inline/spilled bytes. This is bounded compatibility evidence, not a claim that the historical v1 profile or every Cloud regression has been qualified.
