# wip-server

Wip Server is a standalone community server for the Wip client. It provides the private runtime, shared account/organization/Repo APIs, publisher registration and immutable source exchange, verified SQLite BLOB storage, and owner-private live operator administration. Password login, create-and-pair, manual pairing, one-pass sync and foreground watch use the existing client. Public signup/mail and hosted Cloud workflows are not provided.

## Build and run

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

Then create the first account with `dist/wip-server operator`. [Install and run Wip Server](docs/getting-started/install-and-run.md) covers the build prerequisites, paths and supervision.

## Documentation

- [Operator documentation](docs/): install, administration, stopped-state backups, older-snapshot recovery hazards, upgrades and teardown.
- [Engineering documentation](engineering/): the product, architecture, specs, the [CLI reference](engineering/reference/cli.md) and [qualification](engineering/reference/qualification.md).
- [Public compatibility profile](contract/profile/public-profile.md): the wire contract with the unchanged Wip client, and the [conformance suite](contract/fixtures/README.md) that checks it.
- [Private Xcind/Traefik profile](deploy/xcind/README.md): the undeployed reverse-proxy deployment profile.
