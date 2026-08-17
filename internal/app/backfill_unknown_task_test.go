package app

import (
	"testing"
	"time"

	"github.com/hualong/patrol/internal/domain"
)

// backfillResult runs a backfill and turns an abnormal abort into a test
// failure instead of tearing down the whole test binary.
func backfillResult(t *testing.T, svc *Service, terminalID string) (applied int) {
	t.Helper()
	defer func() {
		if rec := recover(); rec != nil {
			t.Fatalf("backfill for terminal %s aborted abnormally: %v", terminalID, rec)
		}
	}()
	n, err := svc.Backfill(terminalID)
	if err != nil {
		t.Fatalf("backfill for terminal %s: %v", terminalID, err)
	}
	return n
}

// TestBackfillSkipsReceiptForUnknownTask describes the expected failure-recovery
// behaviour when a terminal comes back from a no-signal zone carrying a receipt
// for a task the dispatch desk does not know.
//
// Input: terminal TERM-X buffered three events while offline, in this original
// timestamp order — a fire report, a completion receipt for task T-GONE which
// was never dispatched on the desk, and an acceptance receipt for the real task
// T-REAL that is currently assigned.
//
// Expected output: the backfill replays the whole buffer in timestamp order
// without aborting. The unknown-task receipt is skipped, while the fire report
// is recorded and T-REAL moves to accepted, so exactly two events are applied.
// A single unusable event must not discard the rest of the terminal's buffer.
func TestBackfillSkipsReceiptForUnknownTask(t *testing.T) {
	svc, _ := newService(t)
	base := mustTime("2026-08-16T08:00:00Z")

	real := &domain.Task{
		ID: "T-REAL", GroupID: "G1", VehicleID: "V1",
		Route: domain.Route{Waypoints: []domain.Waypoint{{Lat: 38.0, Lng: 100.0}, {Lat: 38.0, Lng: 100.01}}},
	}
	if err := svc.DispatchTask(real); err != nil {
		t.Fatalf("dispatch T-REAL: %v", err)
	}

	svc.CacheEvent("TERM-X", CachedEvent{
		EventID: "E-FIRE", Kind: "report",
		Report: &domain.Report{
			EventID: "E-FIRE", Type: domain.ReportTypeFire, ReporterID: "U1",
			Content: "无信号区山火", EventTime: base, ReportedAt: base.Add(3 * time.Minute),
		},
		OriginTime: base.Add(3 * time.Minute),
	})
	svc.CacheEvent("TERM-X", CachedEvent{
		EventID: "R-GONE", Kind: "receipt",
		Receipt:    &Receipt{TaskID: "T-GONE", Completed: true, CreatedAt: base.Add(4 * time.Minute)},
		OriginTime: base.Add(4 * time.Minute),
	})
	svc.CacheEvent("TERM-X", CachedEvent{
		EventID: "R-REAL", Kind: "receipt",
		Receipt:    &Receipt{TaskID: "T-REAL", Accepted: true, CreatedAt: base.Add(5 * time.Minute)},
		OriginTime: base.Add(5 * time.Minute),
	})
	if got := svc.CachedCount("TERM-X"); got != 3 {
		t.Fatalf("expected 3 buffered events, got %d", got)
	}

	applied := backfillResult(t, svc, "TERM-X")
	if applied != 2 {
		t.Fatalf("expected 2 applied events (the fire report and the T-REAL receipt), got %d", applied)
	}
	if got := svc.Report("E-FIRE"); got == nil {
		t.Fatal("the buffered fire report must be on record after the backfill")
	}
	if got := svc.Task("T-REAL").Status; got != domain.TaskStatusAccepted {
		t.Fatalf("expected T-REAL to reach %s after the backfill, got %s",
			domain.TaskStatusAccepted, got)
	}
	if svc.Task("T-GONE") != nil {
		t.Fatal("the unknown task must not be created by a backfilled receipt")
	}
	if got := svc.CachedCount("TERM-X"); got != 0 {
		t.Fatalf("expected the terminal buffer to be drained, got %d", got)
	}
}

// TestBackfillReceiptsForKnownTasksStillApply keeps the ordinary
// failure-recovery path covered: receipts for known tasks are applied in
// original timestamp order and replaying them stays idempotent.
func TestBackfillReceiptsForKnownTasksStillApply(t *testing.T) {
	svc, _ := newService(t)
	base := mustTime("2026-08-16T08:00:00Z")

	task := &domain.Task{
		ID: "T-OK", GroupID: "G1", VehicleID: "V1",
		Route: domain.Route{Waypoints: []domain.Waypoint{{Lat: 38.0, Lng: 100.0}, {Lat: 38.0, Lng: 100.01}}},
	}
	if err := svc.DispatchTask(task); err != nil {
		t.Fatalf("dispatch: %v", err)
	}

	// Cached out of order on purpose: the accept receipt must be replayed first.
	svc.CacheEvent("TERM-Y", CachedEvent{
		EventID: "R2", Kind: "receipt",
		Receipt:    &Receipt{TaskID: "T-OK", Completed: true, CreatedAt: base.Add(20 * time.Minute)},
		OriginTime: base.Add(20 * time.Minute),
	})
	svc.CacheEvent("TERM-Y", CachedEvent{
		EventID: "R1", Kind: "receipt",
		Receipt:    &Receipt{TaskID: "T-OK", Accepted: true, CreatedAt: base.Add(10 * time.Minute)},
		OriginTime: base.Add(10 * time.Minute),
	})

	if applied := backfillResult(t, svc, "TERM-Y"); applied != 2 {
		t.Fatalf("expected 2 applied receipts, got %d", applied)
	}
	if got := svc.Task("T-OK").Status; got != domain.TaskStatusAccepted {
		t.Fatalf("expected T-OK at %s (completion needs an in-progress task), got %s",
			domain.TaskStatusAccepted, got)
	}

	svc.CacheEvent("TERM-Y", CachedEvent{
		EventID: "R1", Kind: "receipt",
		Receipt:    &Receipt{TaskID: "T-OK", Accepted: true, CreatedAt: base.Add(10 * time.Minute)},
		OriginTime: base.Add(10 * time.Minute),
	})
	if applied := backfillResult(t, svc, "TERM-Y"); applied != 1 {
		t.Fatalf("expected the idempotent replay to be applied without error, got %d", applied)
	}
	if got := svc.Task("T-OK").Status; got != domain.TaskStatusAccepted {
		t.Fatalf("expected T-OK to stay at %s after the replay, got %s",
			domain.TaskStatusAccepted, got)
	}
}
