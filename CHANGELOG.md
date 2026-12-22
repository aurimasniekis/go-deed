# Changelog

All notable changes are documented here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/)
and the project uses [Semantic Versioning](https://semver.org/) (docs/VERSIONING.md).

## [Unreleased]

## [0.7.6] - 2026-12-22

No schema migration and no re-merge: backup prune recognises R2's object-lock refusals; dev-dependency security updates.

### Security
- Development dependencies updated for security advisories: vite 8.3.7, cross-spawn 7.1.2 and parse5 8.1.1 in the web
  UI's build tooling, and vite 6.4.6 with esbuild 0.25 in the docs site. They are development-only, with nothing of
  theirs added to the binary or image. Two moderate minimatch advisories in lint tooling remain open.

### Fixed
- Backup prune now defers R2 bucket-lock refusals, which 0.7.5 still reported as failures: the lock is recognised by
  the `ObjectLockedByBucketPolicy` code or by a message naming it, under any error code. A credential `Access Denied.`
  is still a failure. The prune log lines carry `error.code`, and the delete error no longer says "(object lock?)".

## [0.7.5] - 2026-12-21

No schema migration and no re-merge: backup prune treats object-lock refusals as deferred instead of a failure.

### Fixed
- Backup prune treats an object-lock refusal (S3/R2 `AccessDenied` "locked by the bucket policy", `ObjectLocked`, or
  an `InvalidRequest` about retention) as *deferred*: it logs at Info with the backup id, no longer returns an error and
  no longer produces the `backup prune failed; the backup itself succeeded` warning that alerts key on. New gauge
  `deed_backup_prune_deferred` and a one-line `backup prune finished` summary (deleted, deferred, failed). Other delete
  errors are still reported as before.

## [0.7.4] - 2026-12-20

No schema migration and no re-merge: observed change-log coalescing, a restart that stays reachable while the start-up check runs, and an icon sanitizer fix.

### Security
- SVG icon sanitizer rejects an unclosed or nested `url(` and any value containing a backslash, so an external
  reference can no longer pass as `fill="url(https://…"`. Low impact: icons are rendered through `<img>`.

### Fixed
- Restarts on a large database no longer look like an outage: `deed serve` binds its listeners before opening the
  database. The public listener answers 503 and the management listener answers `/healthz` (live) and `/readyz`
  (503 `starting: <phase>`) while the start-up integrity check runs (about 3 minutes on 5.3 GB, previously no
  listener at all). The check is unchanged and a corrupt database still stops the process before anything is served.
- `/metrics` answers 200 while starting (`deed_ready 0`, `deed_starting 1`, `deed_startup_phase`, `deed_build_info`) so a
  long start records `up=1` and does not fire `DeedDown`; the real registry takes over afterwards. `DeedNotReady`
  ignores starting instances and a new `DeedStartupStuck` alert fires after 15 minutes (promtool-tested), also across a crash loop during start-up (it
  uses `max_over_time(deed_starting[2m])` so restarts do not reset its `for:` timer).
- Docker `HEALTHCHECK --start-period` raised from 20s to 5m to cover the start-up integrity check; the corrupt
  middle-page start-up path is now tested through `runServe`; a TLS config failure in `Serve` shuts down the
  start-up servers.
- Start-up logs the duration of each phase (`startup phase`, `phase`, `event.duration_ms`).
- Observed-only entity changes (runtime status such as Pulse subject counters, with nothing in the effective
  document changed) no longer pile up in the change log, where they could make up nearly all of the database. Each
  such change now replaces the entity's earlier observed row, so an entity keeps one: its latest (ADR-014). Live
  updates, the snapshot dry-run preview and the `/api/v1` changes and history endpoints are unchanged. Every change
  still gets a new sequence number, now with gaps. SSE resume across such a gap replays and does not force a resync.
  Existing rows drain as entities change again, or by retention. No schema migration.

## [0.7.3] - 2026-12-20

No schema migration and no re-merge: backup and prune fixes, and dependency updates for security fixes.

### Security
- Go 1.27.5 (was 1.27.3) for the standard-library findings GO-2026-6859, GO-2026-7037, GO-2026-7038, GO-2026-7039
  and GO-2026-7049.
- golang.org/x/net v0.65.0 (was v0.61.0) for GO-2026-7051 and GO-2026-7052. golang.org/x/crypto v0.61.0 (was v0.58.0)
  moves with it as a transitive dependency.
- klauspost/compress v1.21.0 (was v1.20.1) for GO-2026-6865 (panic on two-block frames).

### Fixed
- Backup pruning no longer stops at the first backup it cannot delete. With an object-lock retention on the bucket,
  the newest droppable backup is still locked, and the old unlocked ones were never reached, so storage grew without
  bound. Prune now logs each backup it cannot delete (`backup.id`, error), skips it and carries on, then still reports
  the failure.
- Backups no longer re-read every stored manifest on each prune and each *Backups* page refresh: manifests are
  immutable, so they are cached by backup id and only new ones are fetched, which stops storage read requests growing
  with the number of stored backups.
- The change-log prune deletes in batches of 5000 rows, each in its own short write transaction, instead of one
  transaction for everything older than the retention. Lowering `retention.change_log` on a large database no longer
  holds the write lock for the whole delete. The number of rows pruned is logged.
- `deed_backup_last_success_timestamp_seconds` (and the last-run and size backup gauges) read 0 after a restart until
  the first backup of the new process, so `DeedBackupMissing` fired for up to a backup interval. They are now restored
  from the backup history at start, and the alert ignores a gauge of 0.

## [0.7.2] - 2026-10-29

No schema migration and no re-merge: a dependency update for a security fix.

### Security
- go-jose v4.1.6 (was v4.1.4) for CVE-2026-116587: parsing a JWK set that contains RSA keys could be made to use
  excessive CPU. Deed parses JWKs when it fetches an OIDC provider's signing keys for single sign-on.

## [0.7.1] - 2026-10-27

No schema migration. On first start every entity is re-merged once in the background (merge rules version 4), which
restores the labels the bug below hid.

### Fixed
- A source that sends an empty object (`labels: {}`, as the HallPass connector does for servers without labels) won
  the whole `/metadata/labels` pointer, wiping other sources' labels and label-rule labels. Empty objects now assert
  nothing per key: labels, annotations and spec objects merge per key, and an empty object only stands when no source
  sets anything at or inside its pointer.

## [0.7.0] - 2026-10-27

Upgrading from 0.6.x: schema migration 11 (label rules) runs at start-up after the usual pre-migration snapshot, then
every entity is re-merged once in the background (merge rules version 3): entities that only annotations or overrides
kept alive are tombstoned (their facets stay and apply again if a source describes the entity again).

### Added
- Label rules: project rules that add labels (such as `group=github`) to entities other sources own, matched by kind,
  describing source and existing labels (globs allowed), below every source and never keeping an entity alive
  (`/projects/{project}/label-rules`, *Settings → Projects → Label rules*, Terraform `deed_label_rule`; schema
  migration 11). Changing a rule re-merges the project's entities. See docs/LABEL_RULES.md.
- Map: *Group by label* in the overview (`group=label:<key>`, one group per value) and a *Labels* section in *Show /
  hide* (`hideLabel=key:value`).
- `GET /entities/label-keys`: the label keys in use with entity and value counts.
- Overrides of entities other sources own (`PUT /entities/{id}/declarations/overrides`) are documented as such, with
  Terraform's `deed_entity_override`.

### Changed
- Annotations and overrides alone no longer keep an entity alive: when the last source lets go of an entity it is
  tombstoned, and its override reads as gone (404) and refuses changes (409) until a source describes it again, when
  it applies again. Entities kept alive only by annotations are tombstoned by the one-time re-merge at start-up
  (merge rules version 3).

## [0.6.0] - 2026-10-27

No schema migration.

### Added
- Map: a *Show / hide* panel (toolbar, `v`) lists the kinds and relationship types on the map with counts; untick to
  hide them, *only* to keep one, *Show all* to reset. Hidden ones stay listed and go to the URL (`hideKind`,
  `hideType`), so saved views keep them.
- Map legend: with colour by relationship type, clicking an entry hides that type's relationships; clicking the
  struck-through entry shows them again.

### Changed
- Node metrics are drawn inside the card (value over title, up to three per row) instead of a strip under it; cards
  with metrics are taller and the layout makes room for them.

## [0.5.1] - 2026-10-27

No schema migration; nothing to re-sync. On first start every entity is re-merged once in the background (log
`catalog.remerge`), which clears conflicts recorded before 0.5.0's rules.

### Fixed
- Conflicts recorded under older merge rules (for example a zone described by two states, whose only differences are
  `terraform/*` labels and annotations) stayed after upgrading to 0.5.0: re-syncing identical facts never re-merges
  an entity. A release that changes the merge rules now re-merges every entity once at start-up (in short batches;
  unchanged entities emit no events), tracked by `catalog.MergeRulesVersion`.
- Terraform import: zone-module rulesets with `count = 1` were named `example.com-cache_rules-0`; a `count` index is
  no longer part of the name (the new `.key` template variable is the resource's own `for_each` key). Existing
  rulesets are renamed on the next sync and keep the old name as an alias.

## [0.5.0] - 2026-10-27

No schema migration. Re-sync `terraform_state`, HallPass, Porch and `pulse_admin` sources after upgrading: entities
that collided on one name come apart, renamed rulesets and certificates keep their old names as aliases, and conflicts
that were only icons or Terraform addresses resolve on the next recompute.

### Fixed
- Terraform import: certificates of different states that all named their resource `origin` merged into one
  `certificate/origin-origin`. Cloudflare origin certificates are now named after their first host
  (`origin-app.example.com`), and an importer whose name for an item changes now follows it: the entity is renamed
  when that source is the only one describing it (the old name stays an alias; a rename in the UI is never undone),
  and split off when other sources describe it too, so entities that collided come apart on the next sync.
- Terraform import: typed fields. Every integer and date-time property a built-in mapping fills is read through the
  new `int:` and `time:` field operators, so a Cloudflare origin certificate's `expires_on`
  (`2041-10-21 13:26:00 +0000 UTC`) becomes RFC 3339 and `unifi_wan`'s `vlan` object gives its `id`, instead of
  failing the kind's schema (`invalid_schema` findings).
- Terraform import: `cloudflare_ruleset` resources in a zone module (all named `default`) are named after the zone and
  resource (`example.com-cache_rules`) instead of `default`, `default-2`, ….
- Source conflicts: differing icons and `terraform/*` labels and annotations (every state has its own address) are no
  longer conflicts, and neither is a value a source policy ranks lower (`field_priority`); the Terraform mappings for
  HallPass servers and roles and Porch applications use the same icons as the HallPass and Porch connectors.
- `pulse_admin`: a Pulse client's name and description are annotations (`pulse/client-name`,
  `pulse/client-description`) instead of the service's displayName and description, which conflicted with the
  service's own connector.

### Added
- Map: *Copy image* copies the whole current map to the clipboard as a PNG at 1:1 scale (every node as a card at
  its real size, not the zoomed-out view), or downloads it where the clipboard cannot take images.
- Mapping field operators `int:` and `time:` and the template function `first` (docs/TERRAFORM_IMPORT.md).

## [0.4.0] - 2026-10-27

Upgrading from 0.3.x: schema migration 10 (binding `guard`, `when_empty` and `on_map`) runs at start-up after the usual
pre-migration snapshot. Existing bindings keep their behaviour; mark the ones to show on the map in *Settings →
Telemetry*.

### Added
- Telemetry bindings: `guard` (the binding applies to an entity only when the guard query returns data; otherwise
  "not applicable") and `when_empty` (the value of an empty scalar result), replacing `or vector(0)` tricks that made
  every entity of a kind look measured and healthy. Editable in *Settings → Telemetry*. Schema migration 10.
- Node metrics on the map: bindings marked `on_map` (scalar chart or health bindings, e.g. CPU, memory and disk
  usage) are drawn in a strip under detailed node cards, tinted by health and refreshed every minute
  (`POST /telemetry/map-metrics`; *Node metrics* in the map options).

### Changed
- Grafana link bindings whose search matches no dashboard return a link to Grafana's own search for the same terms
  (inferred) instead of "no data".

## [0.3.2] - 2026-10-27

No schema migration. Re-sync terraform_state sources to derive the zones that have no records.

### Fixed
- Terraform import: Cloudflare zones without DNS records were not derived. Zone settings, authenticated origin pulls
  and zone rulesets now derive their zone too, named after the `module.zone["<zone>"]` key when no record names it
  (new `derive_only` mappings and `indexKey` template function).
- Ingest: when a source's mapping changes the kind of an item (as `googleworkspace_domain` did from `domain` to
  `service` in 0.3.1), the source's external ID stayed bound to the old entity and every sync failed with "entity … is
  a domain, not a service". The source now withdraws its facet from the old entity and the item resolves by its new
  kind and name.
- Source runs now keep their per-item errors (the first 20: item, code and message) in the run diagnostics, and item
  results name the item, instead of only counting errors.

## [0.3.1] - 2026-10-26

No schema migration. Re-sync terraform_state sources to derive their DNS zones.

### Added
- Terraform import: DNS zones derived from records when a state only passes zone IDs around (a zone module): one
  `dns_zone` per `zone_id`, named after the records' registrable domain (public-suffix aware), unless the state manages
  or looks up the zone. Mappings can declare such synthetic resources (`derive`, `derived.<type>`) and use the
  `registrable` template function.
- Terraform import: a `domain` entity with the same FQDN `contains` the DNS zone and the Google Workspace domain;
  `googleworkspace_domain_alias` is mapped too.
- HallPass connector: `match_kinds` lists the kinds matched by address or hostname (default adds `hypervisor`; custom
  machine kinds such as `vps` can be added).

### Changed
- Terraform import: Google Workspace domains are `service` entities (`type: google_workspace`) contained by the domain,
  instead of `domain` entities.

## [0.3.0] - 2026-10-26

Upgrading from 0.2.0: schema migration 9 (kind map grouping) runs at start-up after the usual pre-migration snapshot;
the built-in catalog adds the `region`, `label`, `network_device`, `network_client` and `firewall_rule` kinds and the
`labeled` relationship type.

### Added
- Map grouping by kind: kinds can declare a map grouping (`grouping.relationship_types`), and the map overview and
  clustering can group entities under the nearest entity of that kind. Built in: `location` and the new `region` kind
  (located_in, runs_on, hosted_on), the new `label` kind with the new `labeled` relationship type, and `group` (owned_by,
  member_of). Custom kinds set it in the kind editor or the API. Cluster cards for project groups now show the project's
  name instead of its ID.
- Map mask mode (toolbar *Mask* or `m`) for screenshots: names, owners, labels, project and source names are replaced by
  stable aliases, and the inspector hides entity details.

- Terraform import: mappings for vSphere standalone ESXi (`data.vsphere_host`, datastores, virtual switches, port
  groups; VMs `runs_on` their host and are `stored_in` their datastore), Cloudflare v5 (`data.cloudflare_zone`,
  rulesets, R2 buckets, origin CA certificates), UniFi (networks, WLANs, devices, clients, firewall policies, port
  forwards, VPN), GitHub Pages, Docker Hub repositories, Google Workspace domains, HallPass servers and roles, and Porch
  applications. A mapping may name a data source (`resource: data.<type>`); other data sources stay ignored.
- Kinds `network_device`, `network_client` and `firewall_rule`.

### Changed
- Map: layered layouts place every connected component in its own region instead of interleaving unrelated chains;
  the members of an expanded group are drawn together in a container (packed in a grid when they are not related to
  each other) that collapses back into the group; an overview group of a single entity is shown as the entity.

### Fixed
- Map: expanding an overview group of more than 50 entities failed with "expected array length <= 50" (the member
  neighbourhood is now fetched in batches).
- Map: the right-click menu did not close when clicking elsewhere on the map.

## [0.2.0] - 2026-10-26

Upgrading from 0.1.0: schema migration 8 (service accounts) runs at start-up; Deed takes a `VACUUM INTO` snapshot of
the database first, as for every migration.

### Added
- **Link** buttons on *Settings → Account & security* to link a single sign-on identity to the signed-in account
  (previously only reachable by URL). A failed link returns to the account page with the reason instead of the
  sign-in page.
- Service accounts: non-human users for automation that authenticate only with API tokens, bounded by their
  installation role and project memberships. `/api/v1/service-accounts` (with token issue, list and revoke; an admin
  token may manage them so automation can rotate its own credential), a *Service accounts* section on the Users page,
  service accounts in the project member picker, and the host command `deed admin token` for the first credential
  ([docs/SERVICE_ACCOUNTS.md](docs/SERVICE_ACCOUNTS.md)).

### Fixed
- The findings page crashed ("Cannot read properties of undefined (reading 'length')") when there were no open
  findings and no filters.

## [0.1.0] - 2026-10-26

First release. It has not been externally reviewed; see [SECURITY.md](SECURITY.md) and the [threat model](docs/THREAT_MODEL.md).

### Added
- Source-aware catalog: projects and bridges, built-in and custom kinds (JSON Schema 2020-12 with compatibility
  checks), relationship types, layered facets with deterministic field-level merge, provenance, conflicts, change
  log and history.
- Authentication (local Argon2id + TOTP + recovery codes, OIDC SSO with JSON-path group claims, bootstrap and
  break-glass recovery), project and installation roles, user and source tokens, CSRF, audit hash chain.
- Ingest protocol (incremental items, snapshots with mass-removal guard, dry-run, observations), pluggable source
  providers: Terraform state (push, S3, HTTP backend), Pulse admin, Pulse `evt.>` tail, GitHub, HallPass, Porch.
- Pulse integration: outbox relay, ingest consumer, tail rollups; SSE live updates.
- Graph API (neighborhood, expand, path, impact, overview), saved views, custom icons. Graph edges list the sources
  asserting them (primary first); the map can colour relationships by source, and installation admins can change
  (and reset) the colour of built-in relationship types.
- Telemetry integrations and named bindings (Prometheus/Mimir, Loki, NATS monitoring, OpenSearch, Grafana, Pulse
  rollups), traffic overlays, telemetry stream.
- Findings, alerts, version intelligence, dashboard summary.
- Web UI: dashboard, inventory with saved views and bulk edits, entity detail (declared vs observed, provenance,
  relations, history, audit), sources, and the map: layered layout with level-of-detail clustering, edge styles
  encoding evidence, traffic overlays, options drawer, keyboard navigation and right-click quick actions.
- Encrypted backups (age, zstd, signed manifests, GFS retention) and offline restore.
- Go SDK (`pkg/deedclient`), `deed-agent` (Docker), synthetic demo seed.
- Deployment assets (distroless image, compose, systemd), Grafana dashboard and alert rules, Cloudflare guide.

[Unreleased]: https://github.com/aurimasniekis/go-deed/compare/v0.7.6...HEAD
[0.7.6]: https://github.com/aurimasniekis/go-deed/compare/v0.7.5...v0.7.6
[0.7.5]: https://github.com/aurimasniekis/go-deed/compare/v0.7.4...v0.7.5
[0.7.4]: https://github.com/aurimasniekis/go-deed/compare/v0.7.3...v0.7.4
[0.7.3]: https://github.com/aurimasniekis/go-deed/compare/v0.7.2...v0.7.3
[0.7.2]: https://github.com/aurimasniekis/go-deed/compare/v0.7.1...v0.7.2
[0.7.1]: https://github.com/aurimasniekis/go-deed/compare/v0.7.0...v0.7.1
[0.7.0]: https://github.com/aurimasniekis/go-deed/compare/v0.6.0...v0.7.0
[0.6.0]: https://github.com/aurimasniekis/go-deed/compare/v0.5.1...v0.6.0
[0.5.1]: https://github.com/aurimasniekis/go-deed/compare/v0.5.0...v0.5.1
[0.5.0]: https://github.com/aurimasniekis/go-deed/compare/v0.4.0...v0.5.0
[0.4.0]: https://github.com/aurimasniekis/go-deed/compare/v0.3.2...v0.4.0
[0.3.2]: https://github.com/aurimasniekis/go-deed/compare/v0.3.1...v0.3.2
[0.3.1]: https://github.com/aurimasniekis/go-deed/compare/v0.3.0...v0.3.1
[0.3.0]: https://github.com/aurimasniekis/go-deed/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/aurimasniekis/go-deed/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/aurimasniekis/go-deed/releases/tag/v0.1.0
