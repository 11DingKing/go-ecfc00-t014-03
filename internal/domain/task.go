package domain

import (
	"errors"
	"math"
	"sort"
	"time"
)

// TaskStatus represents the lifecycle state of a patrol dispatch task.
type TaskStatus string

const (
	TaskStatusCreated    TaskStatus = "created"
	TaskStatusAssigned   TaskStatus = "assigned"
	TaskStatusAccepted   TaskStatus = "accepted"
	TaskStatusInProgress TaskStatus = "in_progress"
	TaskStatusCompleted  TaskStatus = "completed"
	TaskStatusMissed     TaskStatus = "missed"
	TaskStatusCancelled  TaskStatus = "cancelled"
)

// MaxRouteDeviation is the tolerance in meters before a patrol is judged as missed (漏巡).
const MaxRouteDeviation = 50.0

// Waypoint is a point on the prescribed patrol route (规定线路).
type Waypoint struct {
	Lat float64 `json:"lat"`
	Lng float64 `json:"lng"`
}

// TrackPoint is a recorded GPS sample from a patrol terminal.
type TrackPoint struct {
	Lat  float64   `json:"lat"`
	Lng  float64   `json:"lng"`
	Time time.Time `json:"time"`
}

// Route is the prescribed patrol line as an ordered list of waypoints.
type Route struct {
	Waypoints []Waypoint `json:"waypoints"`
}

// Task is a patrol dispatch unit assigned to a group and a vehicle.
type Task struct {
	ID         string       `json:"id"`
	GroupID    string       `json:"group_id"`
	VehicleID  string       `json:"vehicle_id"`
	Route      Route        `json:"route"`
	AssignedAt time.Time    `json:"assigned_at"`
	StartedAt  time.Time    `json:"started_at"`
	EndedAt    time.Time    `json:"ended_at"`
	Status     TaskStatus   `json:"status"`
	Track      []TrackPoint `json:"track"`
	Deviation  float64      `json:"deviation_m"`
	Note       string       `json:"note"`
}

// allowedTaskTransitions defines the legal state-machine edges.
var allowedTaskTransitions = map[TaskStatus]map[TaskStatus]struct{}{
	TaskStatusCreated:    {TaskStatusAssigned: {}, TaskStatusCancelled: {}},
	TaskStatusAssigned:   {TaskStatusAccepted: {}, TaskStatusCancelled: {}},
	TaskStatusAccepted:   {TaskStatusInProgress: {}, TaskStatusCancelled: {}},
	TaskStatusInProgress: {TaskStatusCompleted: {}, TaskStatusMissed: {}, TaskStatusCancelled: {}},
}

// ErrInvalidTransition is returned when a status change is not allowed.
type ErrInvalidTransition struct {
	From TaskStatus
	To   TaskStatus
}

func (e ErrInvalidTransition) Error() string {
	return "patrol: invalid transition " + string(e.From) + " -> " + string(e.To)
}

// canTransition reports whether from -> to is a legal edge (or a no-op).
func canTransition(from, to TaskStatus) bool {
	if from == to {
		return true
	}
	dests, ok := allowedTaskTransitions[from]
	if !ok {
		return false
	}
	_, ok = dests[to]
	return ok
}

// Transition moves the task to a new status, enforcing the state machine.
func (t *Task) Transition(to TaskStatus, now time.Time) error {
	if !canTransition(t.Status, to) {
		return ErrInvalidTransition{From: t.Status, To: to}
	}
	switch to {
	case TaskStatusInProgress:
		t.StartedAt = now
	case TaskStatusCompleted, TaskStatusMissed:
		t.EndedAt = now
	}
	t.Status = to
	return nil
}

// AppendTrack records a track point and refreshes the worst deviation.
func (t *Task) AppendTrack(p TrackPoint) {
	t.Track = append(t.Track, p)
	if d := NearestDistanceToRoute(p, t.Route); d > t.Deviation {
		t.Deviation = d
	}
}

// EvaluateMissed marks an in-progress task as missed once deviation exceeds the threshold.
func (t *Task) EvaluateMissed(now time.Time) bool {
	if t.Status != TaskStatusInProgress {
		return false
	}
	if t.Deviation > MaxRouteDeviation {
		_ = t.Transition(TaskStatusMissed, now)
		return true
	}
	return false
}

// IsClosed reports whether the task is in a terminal state.
func (t *Task) IsClosed() bool {
	switch t.Status {
	case TaskStatusCompleted, TaskStatusMissed, TaskStatusCancelled:
		return true
	}
	return false
}

// SortedTrack returns track points ordered by capture time.
func (t *Task) SortedTrack() []TrackPoint {
	out := make([]TrackPoint, len(t.Track))
	copy(out, t.Track)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time.Before(out[j].Time) })
	return out
}

// Validate checks internal consistency before a task is dispatched.
func (t *Task) Validate() error {
	if t.ID == "" {
		return errors.New("patrol: empty task id")
	}
	if t.GroupID == "" {
		return errors.New("patrol: empty group id")
	}
	if t.VehicleID == "" {
		return errors.New("patrol: empty vehicle id")
	}
	if len(t.Route.Waypoints) < 2 {
		return errors.New("patrol: route needs at least two waypoints")
	}
	return nil
}

// haversine returns the great-circle distance in meters between two coordinates.
func haversine(lat1, lng1, lat2, lng2 float64) float64 {
	const earthRadiusMeters = 6371000.0
	phi1 := lat1 * math.Pi / 180
	phi2 := lat2 * math.Pi / 180
	deltaPhi := (lat2 - lat1) * math.Pi / 180
	deltaLambda := (lng2 - lng1) * math.Pi / 180
	a := math.Sin(deltaPhi/2)*math.Sin(deltaPhi/2) +
		math.Cos(phi1)*math.Cos(phi2)*math.Sin(deltaLambda/2)*math.Sin(deltaLambda/2)
	return earthRadiusMeters * 2 * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))
}

// pointToSegmentDist approximates the perpendicular distance from point p to segment a-b (meters).
func pointToSegmentDist(p, a, b Waypoint) float64 {
	dx := b.Lng - a.Lng
	dy := b.Lat - a.Lat
	if dx == 0 && dy == 0 {
		return haversine(p.Lat, p.Lng, a.Lat, a.Lng)
	}
	t := ((p.Lng-a.Lng)*dx + (p.Lat-a.Lat)*dy) / (dx*dx + dy*dy)
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	closest := Waypoint{Lat: a.Lat + t*dy, Lng: a.Lng + t*dx}
	return haversine(p.Lat, p.Lng, closest.Lat, closest.Lng)
}

// NearestDistanceToRoute returns the minimum distance from a track point to the route polyline.
func NearestDistanceToRoute(p TrackPoint, route Route) float64 {
	wps := route.Waypoints
	if len(wps) == 0 {
		return math.Inf(1)
	}
	pw := Waypoint{Lat: p.Lat, Lng: p.Lng}
	min := haversine(pw.Lat, pw.Lng, wps[0].Lat, wps[0].Lng)
	for i := 1; i < len(wps); i++ {
		d := pointToSegmentDist(pw, wps[i-1], wps[i])
		if d < min {
			min = d
		}
	}
	return min
}
