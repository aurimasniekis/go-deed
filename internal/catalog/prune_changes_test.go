package catalog

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/aurimasniekis/go-deed/internal/store"
	"github.com/aurimasniekis/go-deed/internal/store/storetest"
)

func TestPruneChangeLogInBatches(t *testing.T) {
	ctx := context.Background()
	s := storetest.Open(t)
	svc := &Service{Store: s}
	cutoff := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	const old, fresh, batch = 1234, 7, 100
	seed := func(n int, at time.Time) {
		t.Helper()
		err := s.W().TxNamed(ctx, "test.seed_changes", func(tx *store.Tx) error {
			_, err := tx.Exec(ctx, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < ?)
				INSERT INTO change_log (at, project_id, object_type, object_id, action) SELECT ?, 'p', 'entity', 'e', 'created' FROM n`, n, at.UnixMicro())
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	seed(old, cutoff.Add(-time.Hour))
	seed(fresh, cutoff.Add(time.Hour))

	// More rows than one batch are all removed, newer rows stay.
	n, err := svc.pruneChangeLog(ctx, cutoff, batch)
	if err != nil || n != old {
		t.Fatalf("pruned %d, %v; want %d", n, err, old)
	}
	var left int
	if err := s.R().QueryRowContext(ctx, `SELECT COUNT(*) FROM change_log`).Scan(&left); err != nil || left != fresh {
		t.Fatalf("left %d, %v; want %d", left, err, fresh)
	}
	// A row count that is an exact multiple of the batch size still terminates.
	if n, err := svc.pruneChangeLog(ctx, cutoff.Add(24*time.Hour), fresh); err != nil || n != fresh {
		t.Fatalf("second prune %d, %v", n, err)
	}
	// The public entry point works too.
	seed(3, cutoff.Add(-time.Hour))
	if n, err := svc.PruneChangeLog(ctx, cutoff); err != nil || n != 3 {
		t.Fatalf("PruneChangeLog %d, %v", n, err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := svc.PruneChangeLog(cctx, cutoff); err == nil {
		t.Fatal("cancelled context should stop the prune")
	}
}

// The observed-row coalescing runs inside every ingest transaction, so it must search ix_change_object.
func TestObservedCoalesceUsesIndex(t *testing.T) {
	ctx := context.Background()
	s := storetest.Open(t)
	rows, err := s.R().QueryContext(ctx, "EXPLAIN QUERY PLAN DELETE FROM change_log WHERE seq IN ("+observedCoalesceSelect+")", "e", observedCoalesceBatch)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(plan, "; ")
	if !strings.Contains(got, "ix_change_object") || strings.Contains(got, "SCAN change_log") || strings.Contains(got, "TEMP B-TREE") {
		t.Fatalf("coalesce plan = %q; want a SEARCH using ix_change_object, no SCAN and no sort", got)
	}
}

// The batch delete must search ix_change_at; an ORDER BY seq makes SQLite scan the whole table
// under the write lock even when nothing is left to delete.
func TestPruneChangeLogBatchUsesIndex(t *testing.T) {
	ctx := context.Background()
	s := storetest.Open(t)
	query := "EXPLAIN QUERY PLAN DELETE FROM change_log WHERE seq IN (" + changeLogPruneSelect + ")"
	rows, err := s.R().QueryContext(ctx, query, 1, 100)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(plan, "; ")
	if !strings.Contains(got, "ix_change_at") || strings.Contains(got, "SCAN change_log") {
		t.Fatalf("batch delete plan = %q; want a SEARCH using ix_change_at and no SCAN change_log", got)
	}
}
