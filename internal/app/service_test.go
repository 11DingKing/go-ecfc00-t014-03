package app

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/hualong/patrol/internal/domain"
	"github.com/hualong/patrol/internal/store"
)

func newService(t *testing.T) (*Service, *store.Store) {
	t.Helper()
	s, err := store.New("")
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	return New(s), s
}

func mustTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestDispatchAndCompleteTask(t *testing.T) {
	svc, _ := newService(t)
	task := &domain.Task{
		ID: "T1", GroupID: "G1", VehicleID: "V1",
		Route: domain.Route{Waypoints: []domain.Waypoint{{Lat: 38.0, Lng: 100.0}, {Lat: 38.0, Lng: 100.01}}},
	}
	if err := svc.DispatchTask(task); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if task.Status != domain.TaskStatusAssigned {
		t.Fatalf("expected assigned, got %s", task.Status)
	}
	for _, step := range []struct {
		name string
		fn   func() error
	}{
		{"accept", func() error { return svc.AcceptTask("T1") }},
		{"start", func() error { return svc.StartTask("T1") }},
	} {
		if err := step.fn(); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
	}
	if err := svc.AddTrack("T1", domain.TrackPoint{Lat: 38.0, Lng: 100.005, Time: time.Now()}); err != nil {
		t.Fatalf("track: %v", err)
	}
	if err := svc.CompleteTask("T1"); err != nil {
		t.Fatalf("complete: %v", err)
	}
	if svc.Task("T1").Status != domain.TaskStatusCompleted {
		t.Fatalf("expected completed, got %s", svc.Task("T1").Status)
	}
}

func TestMissedPatrolDetectedByScanner(t *testing.T) {
	svc, _ := newService(t)
	task := &domain.Task{
		ID: "T2", GroupID: "G1", VehicleID: "V1",
		Route: domain.Route{Waypoints: []domain.Waypoint{{Lat: 38.0, Lng: 100.0}, {Lat: 38.0, Lng: 100.01}}},
	}
	_ = svc.DispatchTask(task)
	_ = svc.AcceptTask("T2")
	_ = svc.StartTask("T2")
	// An off-route track is recorded; the task stays in_progress until the
	// background scanner judges 漏巡 (>50m deviation).
	if err := svc.AddTrack("T2", domain.TrackPoint{Lat: 38.0006, Lng: 100.005, Time: time.Now()}); err != nil {
		t.Fatalf("track: %v", err)
	}
	if svc.Task("T2").Status != domain.TaskStatusInProgress {
		t.Fatalf("expected still in_progress before scan, got %s", svc.Task("T2").Status)
	}
	if svc.Task("T2").Deviation <= domain.MaxRouteDeviation {
		t.Fatalf("expected deviation > %v, got %v", domain.MaxRouteDeviation, svc.Task("T2").Deviation)
	}
	missed := svc.MarkMissedPatrols()
	if missed != 1 {
		t.Fatalf("expected 1 missed, got %d", missed)
	}
	if svc.Task("T2").Status != domain.TaskStatusMissed {
		t.Fatalf("expected missed after scan, got %s", svc.Task("T2").Status)
	}
}

func TestReportSLABreachFlag(t *testing.T) {
	svc, _ := newService(t)
	event := mustTime("2026-08-16T08:00:00Z")
	breached := &domain.Report{
		EventID: "EB", Type: domain.ReportTypeFire, ReporterID: "U1",
		Content: "火情", EventTime: event, ReportedAt: event.Add(31 * time.Minute),
	}
	if _, err := svc.SubmitReport(breached); err != nil {
		t.Fatalf("submit: %v", err)
	}
	if !svc.Report("EB").SLABreached {
		t.Fatal("expected SLA breach flagged")
	}
	ok := &domain.Report{
		EventID: "EO", Type: domain.ReportTypeWildlifeAnomaly, ReporterID: "U1",
		Content: "雪豹", EventTime: event, ReportedAt: event.Add(20 * time.Minute),
	}
	if _, err := svc.SubmitReport(ok); err != nil {
		t.Fatalf("submit: %v", err)
	}
	if svc.Report("EO").SLABreached {
		t.Fatal("within-window report should not breach SLA")
	}
}

func TestOfflineBackfillDedup(t *testing.T) {
	svc, _ := newService(t)
	event := mustTime("2026-08-16T08:00:00Z")
	r := &domain.Report{
		EventID: "EX", Type: domain.ReportTypeFire, ReporterID: "U1",
		Content: "缓存火情", EventTime: event, ReportedAt: event.Add(5 * time.Minute),
	}
	// Terminal enters no-signal zone: buffer the report locally.
	svc.CacheEvent("TERM-1", CachedEvent{
		EventID: "EX", Kind: "report", Report: r, OriginTime: event.Add(6 * time.Minute),
	})
	if svc.CachedCount("TERM-1") != 1 {
		t.Fatalf("expected 1 cached, got %d", svc.CachedCount("TERM-1"))
	}
	// Network restored: backfill replays by original timestamp.
	n, err := svc.Backfill("TERM-1")
	if err != nil || n != 1 {
		t.Fatalf("backfill: n=%d err=%v", n, err)
	}
	if svc.Report("EX") == nil {
		t.Fatal("report not persisted after backfill")
	}
	// Retry/duplicate backfill of the same event ID collapses to one record.
	svc.CacheEvent("TERM-1", CachedEvent{
		EventID: "EX", Kind: "report", Report: r, OriginTime: event.Add(7 * time.Minute),
	})
	if _, err := svc.Backfill("TERM-1"); err != nil {
		t.Fatalf("retry backfill: %v", err)
	}
	if len(svc.Reports()) != 1 {
		t.Fatalf("expected single record after dedup, got %d", len(svc.Reports()))
	}
}

func TestOfflineBackfillReceipt(t *testing.T) {
	svc, _ := newService(t)
	task := &domain.Task{
		ID: "TR", GroupID: "G1", VehicleID: "V1",
		Route: domain.Route{Waypoints: []domain.Waypoint{{Lat: 38.0, Lng: 100.0}, {Lat: 38.0, Lng: 100.01}}},
	}
	_ = svc.DispatchTask(task)
	_ = svc.AcceptTask("TR")
	_ = svc.StartTask("TR")
	// Cache a completion receipt while offline, then backfill.
	svc.CacheEvent("TERM-2", CachedEvent{
		EventID: "RECEIPT-TR", Kind: "receipt",
		Receipt:    &Receipt{TaskID: "TR", Completed: true, CreatedAt: time.Now()},
		OriginTime: time.Now(),
	})
	if n, _ := svc.Backfill("TERM-2"); n != 1 {
		t.Fatalf("expected 1 backfilled, got %d", n)
	}
	if svc.Task("TR").Status != domain.TaskStatusCompleted {
		t.Fatalf("expected completed after receipt backfill, got %s", svc.Task("TR").Status)
	}
	// Idempotent: replaying the receipt does not error or regress state.
	svc.CacheEvent("TERM-2", CachedEvent{
		EventID: "RECEIPT-TR", Kind: "receipt",
		Receipt:    &Receipt{TaskID: "TR", Completed: true, CreatedAt: time.Now()},
		OriginTime: time.Now(),
	})
	if _, err := svc.Backfill("TERM-2"); err != nil {
		t.Fatalf("idempotent replay should not error: %v", err)
	}
	if svc.Task("TR").Status != domain.TaskStatusCompleted {
		t.Fatalf("expected still completed, got %s", svc.Task("TR").Status)
	}
}

func TestConcurrentReservationSameVehicle(t *testing.T) {
	svc, _ := newService(t)
	svc.RegisterVehicle("V1")
	svc.RegisterVehicle("V2")
	svc.RegisterVehicle("V3")
	start := mustTime("2026-08-16T08:00:00Z")
	end := mustTime("2026-08-16T12:00:00Z")

	const n = 12
	var wg sync.WaitGroup
	results := make([]domain.ReservationDecision, n)
	for i := 0; i < n; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = svc.ReserveVehicle(domain.Occupation{
				VehicleID: "V1", GroupID: fmt.Sprintf("G%d", i),
				Start: start, End: end, SubmittedAt: start.Add(time.Duration(i)),
			})
		}()
	}
	wg.Wait()

	// Regardless of arrival order, the earliest timestamp (G0) must end up the
	// sole occupant: this is the concurrency boundary for "先到者占用".
	occ := svc.Occupations("V1")
	if len(occ) != 1 {
		t.Fatalf("expected exactly one occupation, got %d: %+v", len(occ), occ)
	}
	if occ[0].GroupID != "G0" {
		t.Fatalf("expected earliest (G0) to occupy, got %s", occ[0].GroupID)
	}
	if !results[0].Granted {
		t.Fatal("earliest reservation should have been granted")
	}
	// Every rejected request must carry a recommendation (no silent conflict).
	for i, r := range results {
		if i == 0 {
			continue
		}
		if !r.Granted && len(r.Recommendations) == 0 {
			t.Fatalf("rejected reservation %d lacks idle recommendations", i)
		}
	}
}

func TestShiftHandoverValidation(t *testing.T) {
	svc, _ := newService(t)
	if err := svc.OpenShift("S1", "officer-A"); err != nil {
		t.Fatalf("open shift: %v", err)
	}
	// Create open (unclosed) events: an unresolved report and an in-progress task.
	event := mustTime("2026-08-16T08:00:00Z")
	_, _ = svc.SubmitReport(&domain.Report{
		EventID: "OPEN-R", Type: domain.ReportTypeFire, ReporterID: "U1",
		Content: "未闭环火情", EventTime: event, ReportedAt: event.Add(time.Minute),
	})
	task := &domain.Task{
		ID: "OPEN-T", GroupID: "G1", VehicleID: "V1",
		Route: domain.Route{Waypoints: []domain.Waypoint{{Lat: 1, Lng: 2}, {Lat: 3, Lng: 4}}},
	}
	_ = svc.DispatchTask(task)
	_ = svc.AcceptTask("OPEN-T")
	_ = svc.StartTask("OPEN-T")

	open := svc.GatherOpenEvents()
	if len(open) != 2 {
		t.Fatalf("expected 2 open events, got %d", len(open))
	}
	// Handover without ownership + next step for every open event must fail.
	if err := svc.HandoverShift("S1", "officer-B", nil); err == nil {
		t.Fatal("expected handover to fail without assignments")
	}
	// Provide responsible owner + next step for every open event.
	assign := map[string]HandoverAssignment{}
	for _, e := range open {
		assign[e.EventID] = HandoverAssignment{Responsible: "officer-A", NextStep: "跟进处置"}
	}
	if err := svc.HandoverShift("S1", "officer-B", assign); err != nil {
		t.Fatalf("handover: %v", err)
	}
	sh := svc.Shift("S1")
	if !sh.IsHandedOver() {
		t.Fatal("expected shift handed over")
	}
	for _, e := range sh.OpenEvents {
		if e.Responsible == "" || e.NextStep == "" {
			t.Fatalf("open event %s missing responsibility/next step", e.EventID)
		}
	}
}

func TestServicePersistenceAcrossInstances(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s1, err := store.New(path)
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	svc1 := New(s1)
	_ = svc1.AddMaterial(&domain.Material{ID: "M1", Name: "对讲机"})
	_ = svc1.CheckoutMaterial("M1", "U1")

	// Reopen the store from disk in a fresh service instance.
	s2, err := store.New(path)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	svc2 := New(s2)
	m := svc2.Material("M1")
	if m == nil || m.Status != domain.MaterialCheckedOut || m.BorrowerID != "U1" {
		t.Fatalf("material state not recovered: %+v", m)
	}
}
