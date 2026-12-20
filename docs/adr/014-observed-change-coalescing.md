# ADR-014: Coalescing observed-only changes in the change log

## Context

An entity change is *observed-only* when nothing in its effective document changed, only its runtime status
(`status.observed`, `status.health`). Busy runtime sources, such as Pulse reporting NATS subjects every few
seconds (bytes and messages retained, last seen), produce such changes constantly. Each one appended a
`change_log` row, and rows are kept for `retention.change_log` (365 days by default). Observed-only rows ended up as
nearly all of the change log, and the change log as most of the database.

Observed-only changes already skip the outbox. They still need to reach live clients: the map and entity pages show
health and status as they change, and the SSE stream (ADR-009) reads the change log after a client's last sequence
number. The snapshot dry run previews a commit by reading the change-log rows it appended before rolling back.

## Options

1. **Notify without persisting.** Live clients would need a second sequence outside the change log, and
   `Last-Event-ID` resume, the dry-run preview and the history API would all need a second source. Too much change
   for the stream contract.
2. **A shorter, separate retention for observed rows.** Simple, but the row count still grows with the change rate
   times the retention, and the right retention depends on the source.
3. **Coalesce to one row per entity.** An observed-only change deletes the entity's earlier observed-only rows and
   appends the new one, with a new sequence number.

## Decision

Option 3. Each observed-only change still appends a row with a new, higher sequence number and fires the live
notification, so the SSE stream, `Last-Event-ID` resume, the dry-run preview and the `/api/v1` history endpoints
work unchanged. Only the history of status churn goes away: an entity keeps at most one `observed` row (its
latest observed change), so these rows are bounded by the number of entities, not by time. Changes to the effective
document (`created`, `updated`, `tombstoned`, `revived`) are never coalesced.

- The coalescing delete runs in the same write transaction, through `ix_change_object`, and removes at most 10
  rows per change. In steady state there is one earlier row. After an upgrade, an entity's existing backlog drains
  10 rows per observed change. The batch is small on purpose: measured on a large ingest commit, draining a
  100-row backlog per entity added about 2.9 s to a 4,000-item commit, because every changed entity pays for its
  deletes inside the one write transaction. A backlog of thousands of rows per entity therefore drains slowly, and
  `retention.change_log` clears it anyway; the one-off cleanup below is the fast path.
- An observed row's `summary.changed` lists the pointers of that change only, not of the rows it replaced.
- **Sequence gaps.** Sequence numbers stay strictly increasing but are no longer dense. A live client never misses
  *state*: a replaced row's state is carried by its newer replacement, and clients refetch what they display. A
  client that lags behind may not see the `summary.changed` pointers of rows that were replaced before it read them. SSE resume
  used to require the row right after `Last-Event-ID` to exist, so that it could detect retention pruning. It now
  checks that the oldest stored row is not newer than `Last-Event-ID + 1`. Pruning removes the oldest rows, so
  this still detects it, while a coalesced gap no longer forces a resync. The 24 h and 10,000-sequence replay
  window is unchanged. Rarely this gives a false resync: if the row at `Last-Event-ID + 1` was the oldest stored row
  and got coalesced, the oldest row is now newer than `last+1`. That errs on the safe side: the client refetches.

## Consequences

- `change_log` stops growing with runtime status churn. The space it already uses is freed only as entities change
  again, or by retention.
- Rows of entities whose observed status no longer changes stay until `retention.change_log`. A one-off cleanup can
  delete every `observed` row except each entity's newest, in batches, followed by `VACUUM` to return the space to
  the file system. Neither needs a schema migration.
- Entity history shows each entity's latest observed change, not every status change.
