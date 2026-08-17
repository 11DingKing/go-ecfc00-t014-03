package background

import (
	"context"
	"testing"
	"time"

	"github.com/hualong/patrol/internal/app"
	"github.com/hualong/patrol/internal/domain"
	"github.com/hualong/patrol/internal/store"
)

func newService(t *testing.T) (*app.Service, *Worker) {
	t.Helper()
	s, err := store.New("")
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	svc := app.New(s)
	return svc, New(svc)
}

func mustTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestScanSLAEscalates(t *testing.T) {
	svc, w := newService(t)
	event := mustTime("2026-08-16T08:00:00Z")
	// Breached fire report still in "submitted" state.
	_, _ = svc.SubmitReport(&domain.Report{
		EventID: "E1", Type: domain.ReportTypeFire, ReporterID: "U1",
		Content: "火情", EventTime: event, ReportedAt: event.Add(40 * time.Minute),
	})
	// Within-window report should not be escalated.
	_, _ = svc.SubmitReport(&domain.Report{
		EventID: "E2", Type: domain.ReportTypeWildlifeAnomaly, ReporterID: "U1",
		Content: "雪豹", EventTime: event, ReportedAt: event.Add(10 * time.Minute),
	})
	escalated := w.ScanSLA()
	if escalated != 1 {
		t.Fatalf("expected 1 escalation, got %d", escalated)
	}
	if svc.Report("E1").Status != domain.ReportStatusEscalated {
		t.Fatalf("expected E1 escalated, got %s", svc.Report("E1").Status)
	}
	if svc.Report("E2").Status != domain.ReportStatusSubmitted {
		t.Fatalf("within-window report should remain submitted, got %s", svc.Report("E2").Status)
	}
	// Re-running should not re-escalate (now escalated, not submitted).
	if w.ScanSLA() != 0 {
		t.Fatal("re-scan should not escalate again")
	}
}

func TestScanMissedPatrols(t *testing.T) {
	svc, w := newService(t)
	task := &domain.Task{
		ID: "T1", GroupID: "G1", VehicleID: "V1",
		Route: domain.Route{Waypoints: []domain.Waypoint{{Lat: 38.0, Lng: 100.0}, {Lat: 38.0, Lng: 100.01}}},
	}
	_ = svc.DispatchTask(task)
	_ = svc.AcceptTask("T1")
	_ = svc.StartTask("T1")
	_ = svc.AddTrack("T1", domain.TrackPoint{Lat: 38.0006, Lng: 100.005, Time: time.Now()})
	missed := w.ScanMissedPatrols()
	if missed != 1 {
		t.Fatalf("expected 1 missed, got %d", missed)
	}
	if svc.Task("T1").Status != domain.TaskStatusMissed {
		t.Fatalf("expected missed, got %s", svc.Task("T1").Status)
	}
}

func TestBackfillAll(t *testing.T) {
	svc, w := newService(t)
	event := mustTime("2026-08-16T08:00:00Z")
	for _, term := range []string{"TERM-A", "TERM-B"} {
		svc.CacheEvent(term, app.CachedEvent{
			EventID: term + "-E", Kind: "report",
			Report: &domain.Report{
				EventID: term + "-E", Type: domain.ReportTypeFire, ReporterID: "U1",
				Content: "缓存", EventTime: event, ReportedAt: event.Add(time.Minute),
			},
			OriginTime: event.Add(2 * time.Minute),
		})
	}
	total := w.BackfillAll()
	if total != 2 {
		t.Fatalf("expected 2 backfilled, got %d", total)
	}
	if len(svc.Reports()) != 2 {
		t.Fatalf("expected 2 reports after backfill, got %d", len(svc.Reports()))
	}
}

func TestRunSLAMonitorCancellation(t *testing.T) {
	svc, w := newService(t)
	_ = svc
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		w.RunSLAMonitor(ctx, 10*time.Millisecond)
		close(done)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("RunSLAMonitor did not stop after cancel")
	}
}
