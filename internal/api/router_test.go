package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/hualong/patrol/internal/app"
	"github.com/hualong/patrol/internal/domain"
	"github.com/hualong/patrol/internal/store"
)

func newRouter(t *testing.T) (http.Handler, *app.Service) {
	t.Helper()
	s, err := store.New("")
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	svc := app.New(s)
	return NewRouter(svc), svc
}

func do(t *testing.T, h http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode body: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestHTTPHealth(t *testing.T) {
	h, _ := newRouter(t)
	rec := do(t, h, "GET", "/api/health", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("health: %d", rec.Code)
	}
}

func TestHTTPReportSubmitAndDedup(t *testing.T) {
	h, _ := newRouter(t)
	event := time.Date(2026, 8, 16, 8, 0, 0, 0, time.UTC)
	r := domain.Report{
		EventID: "H1", Type: domain.ReportTypeFire, ReporterID: "U1",
		Content: "山火", EventTime: event, ReportedAt: event.Add(5 * time.Minute),
	}
	rec := do(t, h, "POST", "/api/reports", r)
	if rec.Code != http.StatusCreated {
		t.Fatalf("first submit: %d %s", rec.Code, rec.Body.String())
	}
	// Re-submit the same event id: must merge (200) rather than create a duplicate.
	rec2 := do(t, h, "POST", "/api/reports", r)
	if rec2.Code != http.StatusOK {
		t.Fatalf("dedup submit: %d %s", rec2.Code, rec2.Body.String())
	}
	var got struct {
		Report *domain.Report `json:"report"`
		Merged bool           `json:"merged"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !got.Merged {
		t.Fatal("second submit should report merged=true")
	}
	rec3 := do(t, h, "GET", "/api/reports", nil)
	var list []*domain.Report
	if err := json.Unmarshal(rec3.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("expected single report after dedup, got %d", len(list))
	}
}

func TestHTTPVehicleReserveConflict(t *testing.T) {
	h, _ := newRouter(t)
	do(t, h, "POST", "/api/vehicles", map[string]string{"id": "V1"})
	do(t, h, "POST", "/api/vehicles", map[string]string{"id": "V2"})
	start := time.Date(2026, 8, 16, 8, 0, 0, 0, time.UTC)
	first := domain.Occupation{
		VehicleID: "V1", GroupID: "G1", Start: start, End: start.Add(4 * time.Hour), SubmittedAt: start,
	}
	rec := do(t, h, "POST", "/api/vehicles/reserve", first)
	if rec.Code != http.StatusOK {
		t.Fatalf("first reserve: %d %s", rec.Code, rec.Body.String())
	}
	var dec1 domain.ReservationDecision
	json.Unmarshal(rec.Body.Bytes(), &dec1)
	if !dec1.Granted {
		t.Fatal("first reservation should be granted")
	}
	second := domain.Occupation{
		VehicleID: "V1", GroupID: "G2", Start: start.Add(time.Hour), End: start.Add(5 * time.Hour),
		SubmittedAt: start.Add(time.Second),
	}
	rec2 := do(t, h, "POST", "/api/vehicles/reserve", second)
	if rec2.Code != http.StatusOK {
		t.Fatalf("second reserve: %d", rec2.Code)
	}
	var dec2 domain.ReservationDecision
	json.Unmarshal(rec2.Body.Bytes(), &dec2)
	if dec2.Granted {
		t.Fatal("overlapping reservation should not be granted")
	}
	if len(dec2.Recommendations) == 0 {
		t.Fatal("loser should receive idle recommendations")
	}
}

func TestHTTPTaskFlow(t *testing.T) {
	h, _ := newRouter(t)
	body := map[string]any{
		"id": "TF1", "group_id": "G1", "vehicle_id": "V1",
		"waypoints": []map[string]float64{{"lat": 38.0, "lng": 100.0}, {"lat": 38.0, "lng": 100.01}},
	}
	rec := do(t, h, "POST", "/api/tasks", body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create task: %d %s", rec.Code, rec.Body.String())
	}
	for _, path := range []string{"/api/tasks/TF1/accept", "/api/tasks/TF1/start"} {
		if r := do(t, h, "POST", path, nil); r.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, r.Code, r.Body.String())
		}
	}
	track := map[string]any{"lat": 38.0, "lng": 100.005, "time": time.Now().UTC().Format(time.RFC3339)}
	if r := do(t, h, "POST", "/api/tasks/TF1/track", track); r.Code != http.StatusOK {
		t.Fatalf("track: %d %s", r.Code, r.Body.String())
	}
	if r := do(t, h, "POST", "/api/tasks/TF1/complete", nil); r.Code != http.StatusOK {
		t.Fatalf("complete: %d %s", r.Code, r.Body.String())
	}
	rec2 := do(t, h, "GET", "/api/tasks/TF1", nil)
	var task domain.Task
	if err := json.Unmarshal(rec2.Body.Bytes(), &task); err != nil {
		t.Fatalf("decode task: %v", err)
	}
	if task.Status != domain.TaskStatusCompleted {
		t.Fatalf("expected completed, got %s", task.Status)
	}
}

func TestHTTPMaterialCheckoutReturn(t *testing.T) {
	h, _ := newRouter(t)
	do(t, h, "POST", "/api/materials", map[string]string{"id": "M1", "name": "对讲机"})
	rec := do(t, h, "POST", "/api/materials/M1/checkout", map[string]string{"borrower_id": "U1"})
	if rec.Code != http.StatusOK {
		t.Fatalf("checkout: %d %s", rec.Code, rec.Body.String())
	}
	var m domain.Material
	json.Unmarshal(rec.Body.Bytes(), &m)
	if m.Status != domain.MaterialCheckedOut || m.BorrowerID != "U1" {
		t.Fatalf("invalid material state: %+v", m)
	}
	// Wrong borrower cannot return it (核销校验).
	rec2 := do(t, h, "POST", "/api/materials/M1/return", map[string]string{"borrower_id": "U2"})
	if rec2.Code != http.StatusConflict {
		t.Fatalf("wrong borrower return should be 409, got %d", rec2.Code)
	}
	rec3 := do(t, h, "POST", "/api/materials/M1/return", map[string]string{"borrower_id": "U1"})
	if rec3.Code != http.StatusOK {
		t.Fatalf("return: %d %s", rec3.Code, rec3.Body.String())
	}
	var m2 domain.Material
	json.Unmarshal(rec3.Body.Bytes(), &m2)
	if m2.Status != domain.MaterialAvailable {
		t.Fatalf("expected available after return, got %s", m2.Status)
	}
}

func TestHTTPOfflineCacheBackfill(t *testing.T) {
	h, _ := newRouter(t)
	event := time.Date(2026, 8, 16, 8, 0, 0, 0, time.UTC)
	cached := map[string]any{
		"kind":        "report",
		"event_id":    "OFF1",
		"origin_time": event.Add(time.Minute).Format(time.RFC3339),
		"report": domain.Report{
			EventID: "OFF1", Type: domain.ReportTypeFire, ReporterID: "U1",
			Content: "离线缓存", EventTime: event, ReportedAt: event.Add(time.Minute),
		},
	}
	rec := do(t, h, "POST", "/api/terminals/T-A/cache", cached)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("cache: %d %s", rec.Code, rec.Body.String())
	}
	rec2 := do(t, h, "POST", "/api/terminals/T-A/backfill", nil)
	if rec2.Code != http.StatusOK {
		t.Fatalf("backfill: %d %s", rec2.Code, rec2.Body.String())
	}
	rec3 := do(t, h, "GET", "/api/reports/OFF1", nil)
	if rec3.Code != http.StatusOK {
		t.Fatalf("report not found after backfill: %d", rec3.Code)
	}
}
