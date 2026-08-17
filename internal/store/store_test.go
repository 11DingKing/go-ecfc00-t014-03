package store

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/hualong/patrol/internal/domain"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := New("")
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	return s
}

func TestReserveVehicleFirstWinsByTimestamp(t *testing.T) {
	s := newTestStore(t)
	s.RegisterVehicle("V1")
	s.RegisterVehicle("V2")
	start := mustTime("2026-08-16T08:00:00Z")
	end := mustTime("2026-08-16T12:00:00Z")
	first := s.ReserveVehicle(domain.Occupation{
		VehicleID: "V1", GroupID: "G1", Start: start, End: end, SubmittedAt: start,
	})
	if !first.Granted {
		t.Fatal("earliest reservation should be granted")
	}
	second := s.ReserveVehicle(domain.Occupation{
		VehicleID: "V1", GroupID: "G2", Start: start.Add(time.Hour), End: end.Add(time.Hour),
		SubmittedAt: start.Add(time.Second),
	})
	if second.Granted {
		t.Fatal("later reservation should not be granted")
	}
	if second.Conflict == nil || second.Conflict.GroupID != "G1" {
		t.Fatalf("expected conflict with G1, got %+v", second.Conflict)
	}
	if len(second.Recommendations) == 0 || second.Recommendations[0] != "V2" {
		t.Fatalf("expected recommendation V2, got %v", second.Recommendations)
	}
}

func TestReserveVehicleDisplacementEarliestWins(t *testing.T) {
	s := newTestStore(t)
	s.RegisterVehicle("V1")
	start := mustTime("2026-08-16T08:00:00Z")
	end := mustTime("2026-08-16T12:00:00Z")
	// Later timestamp committed first.
	late := s.ReserveVehicle(domain.Occupation{
		VehicleID: "V1", GroupID: "G2", Start: start, End: end, SubmittedAt: start.Add(time.Second),
	})
	if !late.Granted {
		t.Fatal("first-processed reservation should initially be granted")
	}
	if len(late.Evicted) != 0 {
		t.Fatalf("unexpected evictions: %+v", late.Evicted)
	}
	// Earlier timestamp arrives after and displaces the later one.
	early := s.ReserveVehicle(domain.Occupation{
		VehicleID: "V1", GroupID: "G1", Start: start, End: end, SubmittedAt: start,
	})
	if !early.Granted {
		t.Fatal("earliest reservation should win")
	}
	if len(early.Evicted) != 1 || early.Evicted[0].GroupID != "G2" {
		t.Fatalf("expected G2 evicted, got %+v", early.Evicted)
	}
	occ := s.Occupations("V1")
	if len(occ) != 1 || occ[0].GroupID != "G1" {
		t.Fatalf("expected single occupation by G1, got %+v", occ)
	}
}

func TestReserveVehicleIdempotentReplay(t *testing.T) {
	s := newTestStore(t)
	s.RegisterVehicle("V1")
	start := mustTime("2026-08-16T08:00:00Z")
	end := mustTime("2026-08-16T12:00:00Z")
	req := domain.Occupation{VehicleID: "V1", GroupID: "G1", Start: start, End: end, SubmittedAt: start}
	if !s.ReserveVehicle(req).Granted {
		t.Fatal("first reserve should be granted")
	}
	replay := s.ReserveVehicle(req)
	if !replay.Granted || len(replay.Evicted) != 0 {
		t.Fatalf("idempotent replay should be a no-op grant, got %+v", replay)
	}
	if len(s.Occupations("V1")) != 1 {
		t.Fatalf("expected single occupation after replay, got %d", len(s.Occupations("V1")))
	}
}

func TestUpsertReportDedupMerge(t *testing.T) {
	s := newTestStore(t)
	event := mustTime("2026-08-16T08:00:00Z")
	r1 := &domain.Report{
		EventID: "E1", Type: domain.ReportTypeFire, ReporterID: "U1",
		Content: "山火初现", EventTime: event, ReportedAt: event.Add(5 * time.Minute),
		Status: domain.ReportStatusSubmitted,
	}
	merged, err := s.UpsertReport(r1)
	if err != nil || merged {
		t.Fatalf("first upsert should insert, merged=%v err=%v", merged, err)
	}
	r2 := &domain.Report{
		EventID: "E1", Type: domain.ReportTypeFire, ReporterID: "U1",
		Content: "", EventTime: event, ReportedAt: event.Add(5 * time.Minute),
		Status: domain.ReportStatusAcknowledged,
	}
	merged, err = s.UpsertReport(r2)
	if err != nil || !merged {
		t.Fatalf("second upsert should merge, merged=%v err=%v", merged, err)
	}
	got := s.Report("E1")
	if got == nil {
		t.Fatal("report missing after merge")
	}
	if got.Content != "山火初现" {
		t.Fatalf("merge should keep non-empty content, got %q", got.Content)
	}
	if got.Status != domain.ReportStatusAcknowledged {
		t.Fatalf("merge should keep most progressed status, got %s", got.Status)
	}
	if len(s.Reports()) != 1 {
		t.Fatalf("expected exactly one report after dedup, got %d", len(s.Reports()))
	}
}

func TestStorePersistenceReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s1, err := New(path)
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	s1.RegisterVehicle("V1")
	task := &domain.Task{
		ID: "T1", GroupID: "G1", VehicleID: "V1", Status: domain.TaskStatusAssigned,
		Route: domain.Route{Waypoints: []domain.Waypoint{{Lat: 1, Lng: 2}, {Lat: 3, Lng: 4}}},
	}
	if err := s1.SaveTask(task); err != nil {
		t.Fatalf("save task: %v", err)
	}

	s2, err := New(path)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if got := s2.Task("T1"); got == nil || got.Status != domain.TaskStatusAssigned {
		t.Fatalf("task not reloaded: %+v", got)
	}
	vehicles := s2.Vehicles()
	found := false
	for _, v := range vehicles {
		if v == "V1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("vehicle not reloaded: %v", vehicles)
	}
}

func mustTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}
