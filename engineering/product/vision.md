# Wip Server vision

**Date**: 2026-12-23

**Status**: draft

---

## Problem Statement

### The Scenario

TODO: describe who needs a self-hosted server for the Wip client, and what
running without one costs them.

### Why Existing Solutions Fall Short

| Solution | Limitation |
|---|---|
| Wip Cloud | TODO: state why hosted Cloud does not serve these users |

### The Gap

TODO: state the gap in one or two sentences.

---

## Product Vision

Wip Server is a standalone community server for the unchanged Wip client. It
provides the private runtime, shared account, organization and Repo APIs,
publisher registration and immutable source exchange, verified SQLite BLOB
storage, and owner-private live operator administration.

1. **The client stays unchanged**: password login, create-and-pair, manual
   pairing, one-pass sync and foreground watch use the existing client, under
   the [public compatibility profile](../../contract/profile/public-profile.md).
2. **One owner process**: the server runs as one owner process with local SQLite
   storage, embedded migrations and BLOB bytes. A source checkout, Node, PHP,
   SMTP, an external database and a service manager are not runtime
   dependencies.
3. **Private administration**: the operator administers the server through a
   local socket, not a public endpoint.
4. **Claims follow qualification**: platform and runtime claims require
   executed qualification.

---

## Core Concepts

### Account

A person who signs in with a password. The operator provisions accounts; each
account receives a personal organization.

### Organization

The owner of Repos. Shared organizations have explicit owner and member access.

### Repo

A server Repo that a client pairs with a local repository. It holds the Repo's
sources, publishers and blobs.

### Publisher

A client installation registered to publish into a Repo. The operator can revoke
and restore a publisher.

---

## Non-Goals

What this product explicitly does NOT do:

- **Public signup, mail and hosted Cloud workflows**: Wip Server does not provide
  them; accounts are provisioned by the operator.
- **The wire surface that the profile excludes**: Amp OIDC, browser and public
  administration, push channels, second blob backends and the rest of the
  [profile's exclusions](../../contract/profile/public-profile.md#12-exclusions-carried-from-the-accepted-plan-and-client-inventory).
- **The v1 exclusions of the `wip-server-contract` matter**: billing,
  subscriptions, payments or any commercial Cloud dependency; a browser or public
  administration API; public signup, invitations, reset delivery or mandatory
  SMTP; Amp OIDC, delegation or Orb bootstrap, LDAP or other external identity;
  SSE, a server watcher, daemon authority or a replacement sync engine; S3/R2, a
  second blob backend, cross-repo dedup, compression or chunking; distributed
  replication, HA, network-filesystem or multi-writer qualification; ACME or live
  certificate reload; online backup automation, automatic blob GC, SLA or
  capacity promises; Cloud server-state migration or automatic retained-binding
  retargeting; alternative-client semantics, live-store forking and server
  ownership election.
- **Windows servers in v1**: Linux and macOS on amd64 and arm64 are the v1
  qualification targets; Windows server is deferred.

Publication of Wip Server requires separate authorization.

---

## Success Criteria

How we know the product is working:

- [ ] The unchanged Wip client completes its supported journeys against Wip
  Server, as the [lifecycle conformance](../reference/qualification.md#lifecycle-conformance)
  run shows.
- [ ] TODO: add the criteria that the project owners set.

---

## Related Documents

- [Wip Server overview](../architecture/overview.md)
- [Public compatibility profile](../../contract/profile/public-profile.md)
- [Tech stack](../implementation/tech-stack.md)
