# HTTP exposure and proxies

**Date**: 2026-12-23

**Status**: implemented

---

## Overview

Wip Server serves plain HTTP on the listener that `init` stored. Operators choose
how to expose it: loopback only, direct HTTP, an SSH tunnel, or an HTTPS reverse
proxy that they mark as trusted.

**Related Documents**:

- [Server state lifecycle](server-state-lifecycle.md)
- [Private Xcind/Traefik profile](../../deploy/xcind/README.md)
- [Administer Wip Server](../../docs/guides/administer-server.md)

---

## Behavior

### Direct HTTP

Direct HTTP is a supported initial operating and test path. It is plaintext: HTTP
does not encrypt or authenticate transport, so operators should evaluate their
network threat model before exposing a listener beyond loopback, and use HTTPS, a
reverse proxy or another safer transport where appropriate. Direct HTTP support
is operational flexibility, not assurance that any particular network is safe.

### Listener and external URL

The actual backend listener is the initialized `--listen-host`/`--listen-port`
pair. The `--external-url` authority is the externally correct scheme and host
used in runtime URLs and health evidence; it does not by itself change the
listener.

### Trusted proxies

With no `--trusted-proxy`, forwarded scheme and host headers are ignored. When a
reverse proxy is used, initialize with the exact proxy IP or CIDR as
`--trusted-proxy` so only that boundary can supply forwarded headers; do not use
a wildcard.

For an HTTPS reverse-proxy deployment, initialize with the deliberate external
HTTPS authority and the specific trusted proxy boundary.

---

## Open Questions

- [ ] Exact Docker/Xcind profile, network and certificate issuance, and real
  public-TLS deployment qualification, are deferred until a suitable Xcind
  environment is available. They are prerequisites before advertising that
  deployment profile. Existing standalone Traefik/test-CA qualification is
  useful evidence, but it is not Xcind qualification. See the undeployed
  [private Xcind/Traefik profile](../../deploy/xcind/README.md).
