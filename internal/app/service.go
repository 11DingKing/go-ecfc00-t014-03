package app

import (
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/hualong/patrol/internal/domain"
	"github.com/hualong/patrol/internal/store"
)

// Receipt is a terminal acknowledgement of a task step, cached while offline.
type Receipt struct {
	TaskID    string
	GroupID   string
	Accepted  bool
	Completed bool
	CreatedAt time.Time
}

// CachedEvent is an offline-buffered terminal event awaiting backfill.
type CachedEvent struct {
	EventID    string
	Kind       string // "report" or "receipt"
	Report     *domain.Report
	Receipt    *Receipt
	OriginTime time.Time
}

// OfflineCache is the per-terminal local buffer used in no-signal zones.
type OfflineCache struct {
	TerminalID string
	events     []CachedEvent
}

// HandoverAssignment pairs a responsible owner with the next step for one event.
type HandoverAssignment struct {
	Responsible string
	NextStep    string
}

// Service orchestrates the four workflows over the persistent store and owns
// the offline terminal caches plus the backfill (failure-recovery) path.
type Service struct {
	store *store.Store
	now   func() time.Time

	cacheMu sync.Mutex
	caches  map[string]*OfflineCache
}

// New creates an application service backed by the given store.
func New(s *store.Store) *Service {
	return &Service{store: s, now: time.Now, caches: map[string]*OfflineCache{}}
}

// SetClock replaces the clock (for deterministic tests).
func (s *Service) SetClock(now func() time.Time) {
	if now != nil {
		s.now = now
	}
}

// --- Workflow 1: patrol task dispatch ---------------------------------------

// DispatchTask validates, assigns and persists a new patrol task.
func (s *Service) DispatchTask(t *domain.Task) error {
	if err := t.Validate(); err != nil {
		return err
	}
	if t.Status == "" {
		t.Status = domain.TaskStatusCreated
	}
	if t.AssignedAt.IsZero() {
		t.AssignedAt = s.now()
	}
	if err := t.Transition(domain.TaskStatusAssigned, s.now()); err != nil {
		return err
	}
	s.store.RegisterVehicle(t.VehicleID)
	return s.store.SaveTask(t)
}

// AcceptTask records a group's acknowledgement of an assigned task.
func (s *Service) AcceptTask(id string) error {
	t := s.store.Task(id)
	if t == nil {
		return fmt.Errorf("task %s not found", id)
	}
	if err := t.Transition(domain.TaskStatusAccepted, s.now()); err != nil {
		return err
	}
	return s.store.SaveTask(t)
}

// StartTask begins patrol execution.
func (s *Service) StartTask(id string) error {
	t := s.store.Task(id)
	if t == nil {
		return fmt.Errorf("task %s not found", id)
	}
	if err := t.Transition(domain.TaskStatusInProgress, s.now()); err != nil {
		return err
	}
	return s.store.SaveTask(t)
}

// AddTrack appends a GPS sample to an in-progress task and re-evaluates 漏巡.
func (s *Service) AddTrack(id string, p domain.TrackPoint) error {
	t := s.store.Task(id)
	if t == nil {
		return fmt.Errorf("task %s not found", id)
	}
	if t.Status != domain.TaskStatusInProgress {
		return fmt.Errorf("task %s not in progress", id)
	}
	t.AppendTrack(p)
	return s.store.SaveTask(t)
}

// CompleteTask closes a task that is still in progress.
func (s *Service) CompleteTask(id string) error {
	t := s.store.Task(id)
	if t == nil {
		return fmt.Errorf("task %s not found", id)
	}
	if err := t.Transition(domain.TaskStatusCompleted, s.now()); err != nil {
		return err
	}
	return s.store.SaveTask(t)
}

// MarkMissedPatrols marks in-progress tasks as missed when off-route >50m.
// Returns the number of tasks newly flagged.
func (s *Service) MarkMissedPatrols() int {
	missed := 0
	for _, t := range s.store.Tasks() {
		if t.Status != domain.TaskStatusInProgress {
			continue
		}
		if t.Deviation > domain.MaxRouteDeviation {
			if err := t.Transition(domain.TaskStatusMissed, s.now()); err == nil {
				_ = s.store.SaveTask(t)
				missed++
			}
		}
	}
	return missed
}

// Task exposes a task for the API layer.
func (s *Service) Task(id string) *domain.Task { return s.store.Task(id) }

// Tasks exposes all tasks for the API/background layers.
func (s *Service) Tasks() []*domain.Task { return s.store.Tasks() }

// --- Workflow 2: fire & wildlife anomaly reporting -------------------------

// SubmitReport persists a report with idempotency by EventID and SLA evaluation.
// The same EventID arriving twice (e.g. via direct submit and offline backfill)
// collapses to a single merged record.
func (s *Service) SubmitReport(r *domain.Report) (merged bool, err error) {
	if r.ReceivedAt.IsZero() {
		r.ReceivedAt = s.now()
	}
	if r.Status == "" {
		r.Status = domain.ReportStatusSubmitted
	}
	r.CheckSLA()
	if err := r.Validate(); err != nil {
		return false, err
	}
	return s.store.UpsertReport(r)
}

// AcknowledgeReport moves a report to acknowledged.
func (s *Service) AcknowledgeReport(eventID string) error {
	r := s.store.Report(eventID)
	if r == nil {
		return fmt.Errorf("report %s not found", eventID)
	}
	if err := r.Transition(domain.ReportStatusAcknowledged); err != nil {
		return err
	}
	return s.store.SaveReport(r)
}

// ResolveReport closes a report.
func (s *Service) ResolveReport(eventID string) error {
	r := s.store.Report(eventID)
	if r == nil {
		return fmt.Errorf("report %s not found", eventID)
	}
	if err := r.Transition(domain.ReportStatusResolved); err != nil {
		return err
	}
	return s.store.SaveReport(r)
}

// EscalateReport marks an unresolved report as escalated (used by the SLA monitor).
func (s *Service) EscalateReport(eventID string) error {
	r := s.store.Report(eventID)
	if r == nil {
		return fmt.Errorf("report %s not found", eventID)
	}
	if r.IsClosed() {
		return nil
	}
	if err := r.Transition(domain.ReportStatusEscalated); err != nil {
		return err
	}
	return s.store.SaveReport(r)
}

func (s *Service) Report(id string) *domain.Report { return s.store.Report(id) }
func (s *Service) Reports() []*domain.Report       { return s.store.Reports() }

// --- Workflow 3: vehicle & material reservation ---------------------------

// RegisterVehicle registers a known patrol vehicle.
func (s *Service) RegisterVehicle(id string) { s.store.RegisterVehicle(id) }

// Vehicles returns all registered vehicle IDs.
func (s *Service) Vehicles() []string { return s.store.Vehicles() }

// ReserveVehicle applies the timestamp-sorted occupancy rule.
func (s *Service) ReserveVehicle(req domain.Occupation) domain.ReservationDecision {
	return s.store.ReserveVehicle(req)
}

// Occupations returns committed occupations for a vehicle.
func (s *Service) Occupations(vehicleID string) []domain.Occupation {
	return s.store.Occupations(vehicleID)
}

// AddMaterial registers a lendable material.
func (s *Service) AddMaterial(m *domain.Material) error {
	if m.ID == "" || m.Name == "" {
		return errors.New("material: id and name required")
	}
	if m.Status == "" {
		m.Status = domain.MaterialAvailable
	}
	return s.store.SaveMaterial(m)
}

// CheckoutMaterial lends a material to a borrower (出库登记领用人).
func (s *Service) CheckoutMaterial(id, borrowerID string) error {
	m := s.store.Material(id)
	if m == nil {
		return fmt.Errorf("material %s not found", id)
	}
	if err := m.Checkout(borrowerID, s.now()); err != nil {
		return err
	}
	return s.store.SaveMaterial(m)
}

// ReturnMaterial writes off a checkout, verifying the borrower (归还核销).
func (s *Service) ReturnMaterial(id, borrowerID string) error {
	m := s.store.Material(id)
	if m == nil {
		return fmt.Errorf("material %s not found", id)
	}
	if err := m.Return(borrowerID); err != nil {
		return err
	}
	return s.store.SaveMaterial(m)
}

func (s *Service) Material(id string) *domain.Material { return s.store.Material(id) }
func (s *Service) Materials() []*domain.Material       { return s.store.Materials() }

// --- Workflow 4: shift handover & log archiving ---------------------------

// OpenShift starts a new duty period for the outgoing officer.
func (s *Service) OpenShift(id, outgoing string) error {
	if id == "" || outgoing == "" {
		return errors.New("shift: id and outgoing officer required")
	}
	sh := &domain.Shift{ID: id, Outgoing: outgoing, StartedAt: s.now(), Status: domain.ShiftActive}
	return s.store.SaveShift(sh)
}

// GatherOpenEvents collects unclosed reports and tasks that must be transferred.
func (s *Service) GatherOpenEvents() []domain.OpenEvent {
	var out []domain.OpenEvent
	for _, r := range s.store.Reports() {
		if r.IsClosed() {
			continue
		}
		out = append(out, domain.OpenEvent{
			EventID:     r.EventID,
			Kind:        "report",
			Description: fmt.Sprintf("%s report: %s", r.Type, r.Content),
		})
	}
	for _, t := range s.store.Tasks() {
		if t.IsClosed() {
			continue
		}
		out = append(out, domain.OpenEvent{
			EventID:     t.ID,
			Kind:        "task",
			Description: fmt.Sprintf("patrol task %s (%s)", t.ID, t.Status),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].EventID < out[j].EventID })
	return out
}

// HandoverShift transfers a shift to the incoming officer. Every open event
// must carry a responsible owner and a next step (责任人 + 下一步措施).
func (s *Service) HandoverShift(shiftID, incoming string, assign map[string]HandoverAssignment) error {
	sh := s.store.Shift(shiftID)
	if sh == nil {
		return fmt.Errorf("shift %s not found", shiftID)
	}
	open := s.GatherOpenEvents()
	events := make([]domain.OpenEvent, 0, len(open))
	for _, oe := range open {
		a := assign[oe.EventID]
		if a.Responsible == "" || a.NextStep == "" {
			return fmt.Errorf("open event %s (%s) requires responsible owner and next step", oe.EventID, oe.Kind)
		}
		oe.Responsible = a.Responsible
		oe.NextStep = a.NextStep
		events = append(events, oe)
	}
	if err := sh.PrepareHandover(incoming, events, s.now()); err != nil {
		return err
	}
	return s.store.SaveShift(sh)
}

func (s *Service) Shift(id string) *domain.Shift { return s.store.Shift(id) }

// --- Cross-cutting: offline cache & backfill -------------------------------

// CacheEvent buffers a terminal event locally while in a no-signal zone.
func (s *Service) CacheEvent(terminalID string, e CachedEvent) {
	if e.OriginTime.IsZero() {
		e.OriginTime = s.now()
	}
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	if s.caches[terminalID] == nil {
		s.caches[terminalID] = &OfflineCache{TerminalID: terminalID}
	}
	s.caches[terminalID].events = append(s.caches[terminalID].events, e)
}

// CachedCount reports the number of buffered events for a terminal.
func (s *Service) CachedCount(terminalID string) int {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	if c := s.caches[terminalID]; c != nil {
		return len(c.events)
	}
	return 0
}

// KnownTerminals returns the IDs of terminals with buffered events.
func (s *Service) KnownTerminals() []string {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	out := make([]string, 0, len(s.caches))
	for id := range s.caches {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// Backfill replays a terminal's buffered events in original-timestamp order,
// merging by event ID so the dispatch desk keeps a single record per event.
func (s *Service) Backfill(terminalID string) (int, error) {
	s.cacheMu.Lock()
	cache := s.caches[terminalID]
	if cache == nil {
		s.cacheMu.Unlock()
		return 0, nil
	}
	events := cache.events
	cache.events = nil
	delete(s.caches, terminalID)
	s.cacheMu.Unlock()

	sort.SliceStable(events, func(i, j int) bool { return events[i].OriginTime.Before(events[j].OriginTime) })
	applied := 0
	for _, e := range events {
		switch e.Kind {
		case "report":
			if e.Report != nil {
				if _, err := s.SubmitReport(e.Report); err == nil {
					applied++
				}
			}
		case "receipt":
			if e.Receipt != nil {
				if err := s.applyReceipt(e.Receipt); err == nil {
					applied++
				}
			}
		}
	}
	return applied, nil
}

// applyReceipt idempotently applies a cached task acknowledgement.
func (s *Service) applyReceipt(r *Receipt) error {
	t := s.store.Task(r.TaskID)
	if t == nil {
		return fmt.Errorf("task %s not found", r.TaskID)
	}
	switch {
	case r.Completed:
		if t.Status == domain.TaskStatusInProgress {
			if err := t.Transition(domain.TaskStatusCompleted, s.now()); err != nil {
				return err
			}
			return s.store.SaveTask(t)
		}
	case r.Accepted:
		if t.Status == domain.TaskStatusAssigned {
			if err := t.Transition(domain.TaskStatusAccepted, s.now()); err != nil {
				return err
			}
			return s.store.SaveTask(t)
		}
	}
	return nil
}
