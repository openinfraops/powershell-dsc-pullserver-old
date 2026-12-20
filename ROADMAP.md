# Roadmap

This roadmap describes what go-dsc-pull has delivered so far and what is proposed for the next releases. It reflects the state of the project at **v2.0.0** (December 2026).

> **Status:** the sections marked *Proposed* are suggestions, not commitments. Scope and order may change. Sizes are rough estimates (S: up to about a week, M: two to three weeks, L: a month or more). The **2.x roadmap** below lists versions whose scope was decided together; the *Later* sections are open proposals.

## Principles

- **Pull model for Windows.** go-dsc-pull targets the Windows Local Configuration Manager (PowerShell DSC v2, MOF-based). Each node keeps itself compliant between runs, and the server decides what a node receives.
- **Security by default.** Node identity relies on certificates and mTLS, secrets are encrypted, and every administrative change is audited.
- **Operable.** Metrics, syslog, an API, a Terraform/OpenTofu provider and a Zabbix template are first-class, so that the server fits into existing operations.

## Delivered

| Period | Versions | Highlights |
| --- | --- | --- |
| February 2026 | v0.0 to v1.1 | Web console, administrator and user roles, SAML sign-in |
| 19 November to 2 December | v1.4 to v1.11 | Pre-enrollment and per-node compilation, node trash and purge, server-side pagination, configuration diff and rollback, bulk actions, certificate rotation, re-registration policy, per-node secret encryption, append-only audit trail, syslog forwarding, grouped error reports |
| 7 to 12 December | v1.12 to v1.15.1 | Security hardening release series: mTLS enabled by default, indexed API tokens, SAML accounts bound to the identity provider, CSRF protection, encrypted repository credentials, protected installation tree, configuration drift detection, `govulncheck` in CI, pinned CI actions |
| 13 December | v1.16.0 | Hardening release: HTTP security headers on every response, offline-vendored client libraries, content-hash immutable asset caching, log-line injection fixes and SAST cleanup, audit for user/SAML/certificate-rotation operations, drift hardening (per-report resource cap + drift-event retention), legacy API-token path retired, full MS-DSCPM protocol mapped into the docs |
| 15 December | v1.17.0 | Progressive rollout step 1 (deployment rings + gate, force/freeze, dependencies, orphan last ring, rollout screen), strict registration validation, SAST/CSP follow-up (`{{asset}}` auto-escaped, all SQL fully parameterised, `persist-credentials: false` on checkout) |
| 20 December | v2.0.0 | Major release: fail-closed serving paths (quarantine/gate/registration), canonical `AgentId` and safe node names, one versioned migration runner with embedded SQL, progressive rollout step 2 (transitive gate dependencies, observation window), matching-priority visibility, SQLite WAL + indexes + single-read poll path, leveled logging, dialect interface, documentation/release-note pass |

See the `doc/releases/release_v*.md` notes for the details of each version.

## Delivered in v2.0.0

The v2.0.0 items are delivered (see the Delivered table). The release completes
the security and rollout hardening, cleans up the database access and the
logging, and fixes the documentation:

- [x] **Fail-closed serving paths** — quarantine/gate checks and registration
  validation are enforced fail-closed (a DB error on a serving path is a 5xx,
  never a silent success). New-node quarantine and strict registration are the
  secure-by-default on a fresh install; an upgrade keeps the previous behaviour.
- [x] **Canonical `AgentId` and safe node names** — identity is normalized
  (lower-case, dashed) and a node name or configuration name is validated against
  a safe charset before it is used as a filesystem path or passed to the compiler.
- [x] **One versioned migration runner** — a single ordered migration set with
  embedded SQLite/SQL Server variants replaces the three-way schema definition
  (schema + 18 manual scripts + 9 start-up `ensure` functions). Schema 2.0.0
  changes live in one migration.
- [x] **Progressive rollout — step 2** — transitive gate dependencies (a ring
  opens only when each upstream ring is validated **and** its own gate is not
  blocked) and the observation window; matching priority is visible and overlaps
  surfaced.
- [x] **Performance** — SQLite opened in WAL mode with a sane pool, the per-poll
  node read consolidated to two queries, hot-path indexes, leveled logging (the
  per-poll debug lines are opt-in), and the `mysql`/`postgres` dead driver
  branches removed behind a `Dialect` interface.
- [x] **Release and documentation** — version bumped to 2.0.0, breaking changes
  documented at the top of the release note, the MS-DSCPM PDF replaced by a link
  to the official page, and the roadmap / rollout / storage docs updated.

## Delivered in v1.17.0

The v1.17.0 items are delivered (see the Delivered table). The release carried
the first step of the progressive rollout, the strict registration enforcement
deferred from v1.16, and the SAST/CSP follow-up:

- [x] **Strict registration validation** — `registration_validation_mode`
  (default `strict`) rejects a malformed `AgentId` and an empty/whitespace
  `NodeName` at registration; `lax` keeps the v1.16 log-only behavior.
- [x] **Progressive rollout — step 1** (see *Progressive rollout* below): groups
  defined by tags, dependencies, gate state, exclusions and maintenance, audit
  of gate decisions, follow-up screen.
- [x] **SAST/CSP hardening follow-up** — the `{{asset}}` template function
  returns an auto-escaped string instead of `template.URL`, removing the last
  `template.URL` XSS finding on the static-asset builder (defense in depth with
  the existing strict `Content-Security-Policy`).

> **Scope note.** Delivering the rollout pulled forward part of the plan that
> remain in the 2.x line: `promotion_percent`, `observation_minutes`,
> `failure_tolerance_percent` and the automatic freeze on a failure ratio are
> already in v1.17.0. What is left for the 2.x line is the role-oriented
> dependency model and the rest of the rollout roadmap — see the [2.x
> roadmap](#roadmap-the-2x-line-and-beyond).

### Release conditions

Run the full build and test suite, exercise enrollment, report upload and
rotation on **both SQLite and SQL Server**, and announce every behaviour change
in the release note.

## Progressive rollout (delivered in v1.17.0 and v2.0.0)

The progressive rollout — shipped in two steps across **v1.17.0** and
**v2.0.0** — is **delivered**. For the operator guide see
[`doc/dscpull/rollout.md`](doc/dscpull/rollout.md). In short:

- **Groups** are sets of nodes defined by tags. Membership is decided by
  `group_rules` that match on a tag (`tag`) or a tag AND a node-name regex
  (`both`). A rule based on the node name **only** is **not** allowed (R3): the
  node declares its own name at registration, so a bare name is trustable for
  nothing. Only administrators can define rules or change membership; a node can
  never choose its own group and cannot self-tag. A node with **no tag** lands in
  the built-in **Quarantine** ring (never served a configuration) until an admin
  tags it or forces it into a ring with a justification.
- A group declares the groups it **depends on** and a **gate rule**.
- The server evaluates the rule when a node asks for its configuration
  (`GetDscAction`). If the gate is closed, the node is told there is nothing new
  to apply.
- A node counts as having applied version V when the checksum it reports matches
  V and its latest report is a success. Drift status can be required as well.

### Gate rule

A version V is released to group B when, among the **active** nodes of each group
B depends on:

- at least **X %** (default 100 %) have applied V successfully,
- for at least the configured **observation time**,
- and the failure rate stays under the configured maximum, otherwise the rollout
  is frozen.

### Exclusions and safety

- Nodes in the trash and pre-enrolled nodes that have not registered yet are
  excluded from the count.
- A node can be marked *maintenance* by an administrator (audited).
- A node that stopped reporting **blocks** the gate and raises an alert; it is
  never skipped silently.
- An administrator can force a gate, with a reason recorded in the audit trail.
- Cycles in the dependency graph are rejected when the graph is saved.
- **Prerequisite: mTLS must be enforced.** The gate relies on node reports, so a
  node must not be able to report on behalf of another.

### How it was delivered

| Release | Scope | Status |
| --- | --- | --- |
| v1.17.0 | Groups by tag, gate state, dependencies, exclusions and maintenance, audit, follow-up screen; **plus** configurable `promotion_percent`, observation time and automatic freeze on failure rate | Delivered |
| v2.0.0 | Transitive gate dependencies (a dependency is satisfied only when it is validated **and** its own gate is not blocked) and the observation window; matching-priority visibility and overlap surfacing | Delivered |

## Roadmap: the 2.x line and beyond

The versions below were scoped together. Each item is **additive** and, where
relevant, off or neutral by default, so it does not change how existing nodes are
classified or released (see the 2.0.0 stability contract).

### 2.1 — Roles and outbound notifications (M/L)

- **Operator / read-only roles** beyond administrator and user: an operator may
  freeze/pause a rollout and read state, but **never** tag or release
  (membership decisions stay admin-only).
- **Outbound notifications**: webhooks (and e-mail / Teams / Slack) for drift,
  error spikes, gate transitions and security events. The webhook event names
  become part of the 2.x stability contract.

### 2.2 — Per-node enrollment keys, change freeze, maintenance freeze (M)

- **Per-node enrollment key**: a one-time, per-node key that authenticates a
  pre-enrolled node (closes the pre-enrolled/merged limitation). It adds node
  authentication, **not** a new classification: the node keeps its tags and ring.
- **Change freeze**: a global overlay, off by default, evaluated before the
  rings; it never reclassifies a node.
- **Global maintenance freeze** with an MFA step-up to override.

### 2.3 — Ephemeral pools, waves, incremental compilation (M/L)

- **Ephemeral pools**: pool tokens carry the tag the node receives at
  registration, so an ephemeral node is classified at enrollment by its token;
  nodes without a token behave as today.
- **Waves inside a ring**: an optional setting on the ring policy (a single wave
  at 100 % is the default and equals today's behaviour); nodes can be released in
  e.g. 10 %, 50 %, 100 % waves selected by a stable hash of the node id.
- **Incremental compilation**: compile only the configurations that changed.

### 3.0 — (TBD)

A future major release. Its scope is not yet decided; it will be the first place
where a change to the 2.x stability contract (see the 2.0.0 contract) can be
made.

## Later: Enterprise access (Proposed, size L)

Items not yet assigned to a specific release:

- [ ] OIDC sign-in (Entra ID, Okta, Keycloak) alongside SAML
- [ ] API tokens limited to specific actions
- [ ] Dependency-graph view in the console
- [ ] Terraform/OpenTofu provider coverage for the rollout and groups API

> Per-node enrollment keys, operator roles and outbound notifications are now
> scoped in the [2.x roadmap](#roadmap-the-2x-line-and-beyond) above.

## Later: Operations and compliance (Proposed)

- [ ] Tamper-evident audit trail (hash chain) and signed exports
- [ ] Rotation procedure for the credential-encryption key
- [ ] Documented and scripted backup and restore (database, secrets certificate, configuration)
- [ ] Grafana dashboards for the existing Prometheus metrics
- [ ] Multi-instance operation and a shared rate limiter (high availability)
- [ ] Pre-publication checks for configurations (Pester, MOF validation) in the Git workflow

## Out of scope

- DSC v3, Linux or macOS nodes: they use a different protocol; go-dsc-pull targets the Windows LCM.
- General-purpose orchestration across arbitrary actions and machines: use an orchestration tool next to go-dsc-pull. The server can integrate with it, for example by sending a webhook on drift or by exposing an API-driven inventory.

## How to influence the roadmap

- Open a GitHub issue describing the use case, the size of your fleet and the database you run.
- Report vulnerabilities **privately** as described in [`SECURITY.md`](SECURITY.md) (GitHub Security Advisory), never in a public issue.
