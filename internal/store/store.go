package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/hualong/patrol/internal/domain"
)

// snapshot is the on-disk representation of the whole aggregate set.
type snapshot struct {
	Tasks       []*domain.Task                 `json:"tasks"`
	Reports     []*domain.Report               `json:"reports"`
	Materials   []*domain.Material             `json:"materials"`
	Shifts      []*domain.Shift                `json:"shifts"`
	Occupations map[string][]domain.Occupation `json:"occupations"`
	Vehicles    []string                       `json:"vehicles"`
}

// Store is the persistence facade for all aggregates. It is safe for concurrent
// use: every mutation takes a single process-wide lock and writes the JSON
// snapshot atomically (temp file + rename).
type Store struct {
	mu          sync.Mutex
	path        string
	tasks       map[string]*domain.Task
	reports     map[string]*domain.Report
	materials   map[string]*domain.Material
	shifts      map[string]*domain.Shift
	occupations map[string][]domain.Occupation
	vehicles    map[string]struct{}
}

// New creates a store backed by the given JSON file. An empty path keeps the
// store entirely in memory (used by tests).
func New(path string) (*Store, error) {
	s := &Store{
		path:        path,
		tasks:       map[string]*domain.Task{},
		reports:     map[string]*domain.Report{},
		materials:   map[string]*domain.Material{},
		shifts:      map[string]*domain.Shift{},
		occupations: map[string][]domain.Occupation{},
		vehicles:    map[string]struct{}{},
	}
	if path == "" {
		return s, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) load() error {
	data, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if len(data) == 0 {
		return nil
	}
	var snap snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return err
	}
	for _, t := range snap.Tasks {
		s.tasks[t.ID] = t
	}
	for _, r := range snap.Reports {
		s.reports[r.EventID] = r
	}
	for _, m := range snap.Materials {
		s.materials[m.ID] = m
	}
	for _, sh := range snap.Shifts {
		s.shifts[sh.ID] = sh
	}
	for k, v := range snap.Occupations {
		s.occupations[k] = append([]domain.Occupation(nil), v...)
	}
	for _, v := range snap.Vehicles {
		s.vehicles[v] = struct{}{}
	}
	return nil
}

func (s *Store) persistLocked() error {
	if s.path == "" {
		return nil
	}
	snap := snapshot{
		Tasks:       make([]*domain.Task, 0, len(s.tasks)),
		Reports:     make([]*domain.Report, 0, len(s.reports)),
		Materials:   make([]*domain.Material, 0, len(s.materials)),
		Shifts:      make([]*domain.Shift, 0, len(s.shifts)),
		Occupations: s.occupations,
	}
	for _, t := range s.tasks {
		snap.Tasks = append(snap.Tasks, t)
	}
	for _, r := range s.reports {
		snap.Reports = append(snap.Reports, r)
	}
	for _, m := range s.materials {
		snap.Materials = append(snap.Materials, m)
	}
	for _, sh := range s.shifts {
		snap.Shifts = append(snap.Shifts, sh)
	}
	for v := range s.vehicles {
		snap.Vehicles = append(snap.Vehicles, v)
	}
	sort.Strings(snap.Vehicles)
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// --- Vehicles ---------------------------------------------------------------

// RegisterVehicle records a known patrol vehicle.
func (s *Store) RegisterVehicle(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.vehicles[id] = struct{}{}
	_ = s.persistLocked()
}

// Vehicles returns all registered vehicle IDs sorted for determinism.
func (s *Store) Vehicles() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.vehicles))
	for v := range s.vehicles {
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

// ReserveVehicle applies the timestamp-sorted occupation rule for a vehicle:
// the reservation with the earliest SubmittedAt among overlapping windows
// wins; later ones are evicted (reported back) or rejected with a recommendation.
// The operation is the system's concurrency boundary for vehicle occupancy.
func (s *Store) ReserveVehicle(req domain.Occupation) domain.ReservationDecision {
	s.mu.Lock()
	defer s.mu.Unlock()
	existing := s.occupations[req.VehicleID]

	// Idempotent replay: an identical reservation already on record is a no-op success.
	for _, o := range existing {
		if o.Overlaps(req) && o.GroupID == req.GroupID && o.Start.Equal(req.Start) &&
			o.End.Equal(req.End) && o.SubmittedAt.Equal(req.SubmittedAt) {
			return domain.ReservationDecision{Granted: true}
		}
	}

	// Find the earliest-submitted overlapping occupation (the incumbent).
	var incumbent *domain.Occupation
	for i := range existing {
		if existing[i].Overlaps(req) {
			if incumbent == nil || existing[i].SubmittedAt.Before(incumbent.SubmittedAt) {
				inc := existing[i]
				incumbent = &inc
			}
		}
	}

	if incumbent != nil && !req.SubmittedAt.Before(incumbent.SubmittedAt) {
		// The incumbent was submitted at or before us: we lose.
		conflict := *incumbent
		return domain.ReservationDecision{
			Granted:         false,
			Conflict:        &conflict,
			Recommendations: s.idleVehiclesLocked(req.Start, req.End, req.VehicleID),
		}
	}

	// We win: evict every overlapping occupation submitted after us.
	kept := make([]domain.Occupation, 0, len(existing)+1)
	var evicted []domain.Occupation
	for _, o := range existing {
		if o.Overlaps(req) && o.SubmittedAt.After(req.SubmittedAt) {
			evicted = append(evicted, o)
			continue
		}
		kept = append(kept, o)
	}
	kept = append(kept, req)
	s.occupations[req.VehicleID] = kept
	if _, ok := s.vehicles[req.VehicleID]; !ok {
		s.vehicles[req.VehicleID] = struct{}{}
	}
	_ = s.persistLocked()
	return domain.ReservationDecision{Granted: true, Evicted: evicted}
}

// idleVehiclesLocked returns vehicle IDs with no overlapping occupation in [start,end].
func (s *Store) idleVehiclesLocked(start, end time.Time, exclude string) []string {
	out := make([]string, 0)
	for vid := range s.vehicles {
		if vid == exclude {
			continue
		}
		free := true
		for _, o := range s.occupations[vid] {
			if o.Overlaps(domain.Occupation{Start: start, End: end}) {
				free = false
				break
			}
		}
		if free {
			out = append(out, vid)
		}
	}
	sort.Strings(out)
	return out
}

// Occupations returns the committed occupations for a vehicle.
func (s *Store) Occupations(vehicleID string) []domain.Occupation {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]domain.Occupation(nil), s.occupations[vehicleID]...)
}

// --- Tasks ------------------------------------------------------------------

func (s *Store) SaveTask(t *domain.Task) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tasks[t.ID] = t
	return s.persistLocked()
}

// Task returns the live task pointer or nil if absent.
func (s *Store) Task(id string) *domain.Task {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tasks[id]
}

// Tasks returns a snapshot copy of all tasks.
func (s *Store) Tasks() []*domain.Task {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*domain.Task, 0, len(s.tasks))
	for _, t := range s.tasks {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// --- Reports ----------------------------------------------------------------

// UpsertReport stores a report keyed by EventID. If the event already exists the
// two records are merged so the dispatch desk keeps exactly one record per event
// (依据事件编号去重合并). It reports whether a merge occurred.
func (s *Store) UpsertReport(r *domain.Report) (merged bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, ok := s.reports[r.EventID]; ok {
		mergeReport(existing, r)
		return true, s.persistLocked()
	}
	s.reports[r.EventID] = r
	return false, s.persistLocked()
}

// mergeReport folds src into dst keeping the earliest original timestamps, the
// latest server receipt time, the most progressed status and any missing fields.
func mergeReport(dst, src *domain.Report) {
	if !src.ReceivedAt.IsZero() && (dst.ReceivedAt.IsZero() || src.ReceivedAt.After(dst.ReceivedAt)) {
		dst.ReceivedAt = src.ReceivedAt
	}
	if dst.EventTime.IsZero() || (!src.EventTime.IsZero() && src.EventTime.Before(dst.EventTime)) {
		dst.EventTime = src.EventTime
	}
	if dst.ReportedAt.IsZero() || (!src.ReportedAt.IsZero() && src.ReportedAt.Before(dst.ReportedAt)) {
		dst.ReportedAt = src.ReportedAt
	}
	if dst.Content == "" {
		dst.Content = src.Content
	}
	if dst.ReporterID == "" {
		dst.ReporterID = src.ReporterID
	}
	if dst.TaskID == "" {
		dst.TaskID = src.TaskID
	}
	if domain.StatusRank(src.Status) > domain.StatusRank(dst.Status) {
		dst.Status = src.Status
	}
	dst.CheckSLA()
}

func (s *Store) Report(eventID string) *domain.Report {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reports[eventID]
}

func (s *Store) Reports() []*domain.Report {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*domain.Report, 0, len(s.reports))
	for _, r := range s.reports {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].EventID < out[j].EventID })
	return out
}

// --- Materials --------------------------------------------------------------

func (s *Store) SaveMaterial(m *domain.Material) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.materials[m.ID] = m
	return s.persistLocked()
}

func (s *Store) Material(id string) *domain.Material {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.materials[id]
}

func (s *Store) Materials() []*domain.Material {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*domain.Material, 0, len(s.materials))
	for _, m := range s.materials {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// --- Shifts -----------------------------------------------------------------

func (s *Store) SaveShift(sh *domain.Shift) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.shifts[sh.ID] = sh
	return s.persistLocked()
}

func (s *Store) Shift(id string) *domain.Shift {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.shifts[id]
}

func (s *Store) Shifts() []*domain.Shift {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*domain.Shift, 0, len(s.shifts))
	for _, sh := range s.shifts {
		out = append(out, sh)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// SaveReport persists a mutated report (e.g. after a status transition).
func (s *Store) SaveReport(r *domain.Report) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reports[r.EventID] = r
	return s.persistLocked()
}
