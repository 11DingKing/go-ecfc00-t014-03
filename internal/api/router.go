package api

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/hualong/patrol/internal/app"
	"github.com/hualong/patrol/internal/domain"
)

// Router wires the application service onto a net/http ServeMux using the
// Go 1.22+ pattern router ({id} path values).
func NewRouter(svc *app.Service) http.Handler {
	mux := http.NewServeMux()
	h := &handler{svc: svc}

	mux.HandleFunc("GET /api/health", h.health)

	// Workflow 1: patrol task dispatch
	mux.HandleFunc("POST /api/tasks", h.createTask)
	mux.HandleFunc("GET /api/tasks", h.listTasks)
	mux.HandleFunc("POST /api/tasks/{id}/accept", h.acceptTask)
	mux.HandleFunc("POST /api/tasks/{id}/start", h.startTask)
	mux.HandleFunc("POST /api/tasks/{id}/track", h.addTrack)
	mux.HandleFunc("POST /api/tasks/{id}/complete", h.completeTask)
	mux.HandleFunc("GET /api/tasks/{id}", h.getTask)

	// Workflow 2: fire & wildlife anomaly reporting
	mux.HandleFunc("POST /api/reports", h.submitReport)
	mux.HandleFunc("GET /api/reports", h.listReports)
	mux.HandleFunc("POST /api/reports/{id}/acknowledge", h.ackReport)
	mux.HandleFunc("POST /api/reports/{id}/resolve", h.resolveReport)
	mux.HandleFunc("GET /api/reports/{id}", h.getReport)

	// Workflow 3: vehicle & material reservation
	mux.HandleFunc("POST /api/vehicles", h.registerVehicle)
	mux.HandleFunc("GET /api/vehicles", h.listVehicles)
	mux.HandleFunc("POST /api/vehicles/reserve", h.reserveVehicle)
	mux.HandleFunc("GET /api/vehicles/{id}/occupations", h.listOccupations)
	mux.HandleFunc("POST /api/materials", h.addMaterial)
	mux.HandleFunc("GET /api/materials", h.listMaterials)
	mux.HandleFunc("POST /api/materials/{id}/checkout", h.checkoutMaterial)
	mux.HandleFunc("POST /api/materials/{id}/return", h.returnMaterial)

	// Workflow 4: shift handover & log archiving
	mux.HandleFunc("POST /api/shifts", h.openShift)
	mux.HandleFunc("POST /api/shifts/{id}/handover", h.handoverShift)
	mux.HandleFunc("GET /api/shifts/{id}", h.getShift)
	mux.HandleFunc("GET /api/shifts/{id}/open-events", h.openEvents)

	// Cross-cutting: offline terminal cache & backfill
	mux.HandleFunc("POST /api/terminals/{id}/cache", h.cacheEvent)
	mux.HandleFunc("POST /api/terminals/{id}/backfill", h.backfill)

	return http.MaxBytesHandler(mux, 1<<20)
}

type handler struct {
	svc *app.Service
}

// --- helpers ----------------------------------------------------------------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func parseTime(s string, fallback time.Time) time.Time {
	if s == "" {
		return fallback
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t
	}
	return fallback
}

// --- health -----------------------------------------------------------------

func (h *handler) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"time":   time.Now().UTC().Format(time.RFC3339),
	})
}

// --- Workflow 1 --------------------------------------------------------------

type createTaskReq struct {
	ID        string            `json:"id"`
	GroupID   string            `json:"group_id"`
	VehicleID string            `json:"vehicle_id"`
	Waypoints []domain.Waypoint `json:"waypoints"`
}

func (h *handler) createTask(w http.ResponseWriter, r *http.Request) {
	var req createTaskReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	t := &domain.Task{
		ID:        req.ID,
		GroupID:   req.GroupID,
		VehicleID: req.VehicleID,
		Route:     domain.Route{Waypoints: req.Waypoints},
	}
	if err := h.svc.DispatchTask(t); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, t)
}

func (h *handler) listTasks(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, h.svc.Tasks())
}

func (h *handler) getTask(w http.ResponseWriter, r *http.Request) {
	t := h.svc.Task(r.PathValue("id"))
	if t == nil {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (h *handler) acceptTask(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.AcceptTask(r.PathValue("id")); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, h.svc.Task(r.PathValue("id")))
}

func (h *handler) startTask(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.StartTask(r.PathValue("id")); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, h.svc.Task(r.PathValue("id")))
}

type trackReq struct {
	Lat  float64 `json:"lat"`
	Lng  float64 `json:"lng"`
	Time string  `json:"time"`
}

func (h *handler) addTrack(w http.ResponseWriter, r *http.Request) {
	var req trackReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	p := domain.TrackPoint{Lat: req.Lat, Lng: req.Lng, Time: parseTime(req.Time, time.Now())}
	if err := h.svc.AddTrack(r.PathValue("id"), p); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, h.svc.Task(r.PathValue("id")))
}

func (h *handler) completeTask(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.CompleteTask(r.PathValue("id")); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, h.svc.Task(r.PathValue("id")))
}

// --- Workflow 2 --------------------------------------------------------------

func (h *handler) submitReport(w http.ResponseWriter, r *http.Request) {
	var rp domain.Report
	if err := json.NewDecoder(r.Body).Decode(&rp); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	merged, err := h.svc.SubmitReport(&rp)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	code := http.StatusCreated
	if merged {
		code = http.StatusOK
	}
	writeJSON(w, code, map[string]any{"report": h.svc.Report(rp.EventID), "merged": merged})
}

func (h *handler) listReports(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, h.svc.Reports())
}

func (h *handler) getReport(w http.ResponseWriter, r *http.Request) {
	rp := h.svc.Report(r.PathValue("id"))
	if rp == nil {
		writeError(w, http.StatusNotFound, "report not found")
		return
	}
	writeJSON(w, http.StatusOK, rp)
}

func (h *handler) ackReport(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.AcknowledgeReport(r.PathValue("id")); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, h.svc.Report(r.PathValue("id")))
}

func (h *handler) resolveReport(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.ResolveReport(r.PathValue("id")); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, h.svc.Report(r.PathValue("id")))
}

// --- Workflow 3 --------------------------------------------------------------

func (h *handler) registerVehicle(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.ID == "" {
		writeError(w, http.StatusBadRequest, "id required")
		return
	}
	h.svc.RegisterVehicle(req.ID)
	writeJSON(w, http.StatusCreated, map[string]string{"id": req.ID})
}

func (h *handler) listVehicles(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, h.svc.Vehicles())
}

func (h *handler) reserveVehicle(w http.ResponseWriter, r *http.Request) {
	var req domain.Occupation
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	dec := h.svc.ReserveVehicle(req)
	writeJSON(w, http.StatusOK, dec)
}

func (h *handler) listOccupations(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.svc.Occupations(r.PathValue("id")))
}

func (h *handler) addMaterial(w http.ResponseWriter, r *http.Request) {
	var m domain.Material
	if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := h.svc.AddMaterial(&m); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, m)
}

func (h *handler) listMaterials(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, h.svc.Materials())
}

func (h *handler) checkoutMaterial(w http.ResponseWriter, r *http.Request) {
	var req struct {
		BorrowerID string `json:"borrower_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := h.svc.CheckoutMaterial(r.PathValue("id"), req.BorrowerID); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, h.svc.Material(r.PathValue("id")))
}

func (h *handler) returnMaterial(w http.ResponseWriter, r *http.Request) {
	var req struct {
		BorrowerID string `json:"borrower_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := h.svc.ReturnMaterial(r.PathValue("id"), req.BorrowerID); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, h.svc.Material(r.PathValue("id")))
}

// --- Workflow 4 --------------------------------------------------------------

func (h *handler) openShift(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID       string `json:"id"`
		Outgoing string `json:"outgoing"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := h.svc.OpenShift(req.ID, req.Outgoing); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, h.svc.Shift(req.ID))
}

func (h *handler) handoverShift(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Incoming    string                            `json:"incoming"`
		Assignments map[string]app.HandoverAssignment `json:"assignments"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := h.svc.HandoverShift(r.PathValue("id"), req.Incoming, req.Assignments); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, h.svc.Shift(r.PathValue("id")))
}

func (h *handler) getShift(w http.ResponseWriter, r *http.Request) {
	sh := h.svc.Shift(r.PathValue("id"))
	if sh == nil {
		writeError(w, http.StatusNotFound, "shift not found")
		return
	}
	writeJSON(w, http.StatusOK, sh)
}

func (h *handler) openEvents(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, h.svc.GatherOpenEvents())
}

// --- Cross-cutting: offline cache & backfill -------------------------------

func (h *handler) cacheEvent(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind       string         `json:"kind"`
		EventID    string         `json:"event_id"`
		OriginTime string         `json:"origin_time"`
		Report     *domain.Report `json:"report"`
		Receipt    *app.Receipt   `json:"receipt"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ev := app.CachedEvent{
		EventID:    req.EventID,
		Kind:       req.Kind,
		Report:     req.Report,
		Receipt:    req.Receipt,
		OriginTime: parseTime(req.OriginTime, time.Now()),
	}
	h.svc.CacheEvent(r.PathValue("id"), ev)
	writeJSON(w, http.StatusAccepted, map[string]int{"cached": h.svc.CachedCount(r.PathValue("id"))})
}

func (h *handler) backfill(w http.ResponseWriter, r *http.Request) {
	n, err := h.svc.Backfill(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"backfilled": n})
}
