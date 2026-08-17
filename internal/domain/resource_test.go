package domain

import (
	"testing"
	"time"
)

func mustTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestOccupationOverlap(t *testing.T) {
	base := Occupation{VehicleID: "V1", GroupID: "G1", Start: mustTime("2026-08-16T08:00:00Z"), End: mustTime("2026-08-16T12:00:00Z")}
	overlap := Occupation{Start: mustTime("2026-08-16T10:00:00Z"), End: mustTime("2026-08-16T14:00:00Z")}
	if !base.Overlaps(overlap) {
		t.Fatal("expected overlapping windows")
	}
	disjoint := Occupation{Start: mustTime("2026-08-16T12:00:00Z"), End: mustTime("2026-08-16T16:00:00Z")}
	if base.Overlaps(disjoint) {
		t.Fatal("boundary-touching windows should not overlap")
	}
}

func TestMaterialCheckoutAndReturn(t *testing.T) {
	m := &Material{ID: "M1", Name: "对讲机", Status: MaterialAvailable}
	if err := m.Checkout("U1", time.Now()); err != nil {
		t.Fatalf("checkout: %v", err)
	}
	if m.Status != MaterialCheckedOut || m.BorrowerID != "U1" {
		t.Fatalf("invalid checkout state: %+v", m)
	}
	if err := m.Return("U1"); err != nil {
		t.Fatalf("return: %v", err)
	}
	if m.Status != MaterialAvailable || m.BorrowerID != "" {
		t.Fatalf("expected available after return, got %+v", m)
	}
}

func TestMaterialDoubleCheckoutFails(t *testing.T) {
	m := &Material{ID: "M1", Name: "急救包", Status: MaterialCheckedOut, BorrowerID: "U1"}
	if err := m.Checkout("U2", time.Now()); err == nil {
		t.Fatal("expected busy error on double checkout")
	}
}

func TestMaterialReturnBorrowerMismatch(t *testing.T) {
	m := &Material{ID: "M1", Name: "对讲机", Status: MaterialCheckedOut, BorrowerID: "U1"}
	if err := m.Return("U2"); err == nil {
		t.Fatal("expected borrower mismatch error")
	}
}

func TestReportSLACheck(t *testing.T) {
	event := mustTime("2026-08-16T08:00:00Z")
	r := &Report{
		EventID:    "E1",
		Type:       ReportTypeFire,
		ReporterID: "U1",
		EventTime:  event,
		ReportedAt: event.Add(31 * time.Minute),
	}
	if !r.CheckSLA() || !r.SLABreached {
		t.Fatal("fire report 31min after event should breach SLA")
	}
	r2 := &Report{
		EventID:    "E2",
		Type:       ReportTypeWildlifeAnomaly,
		ReporterID: "U1",
		EventTime:  event,
		ReportedAt: event.Add(29 * time.Minute),
	}
	if r2.CheckSLA() || r2.SLABreached {
		t.Fatal("wildlife report 29min after event should not breach SLA")
	}
	r3 := &Report{EventID: "E3", Type: ReportTypeOther, ReporterID: "U1"}
	if r3.CheckSLA() {
		t.Fatal("non-SLA report type should never breach")
	}
}
