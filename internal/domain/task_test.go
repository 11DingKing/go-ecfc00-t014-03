package domain

import (
	"testing"
	"time"
)

func TestTaskStateTransitions(t *testing.T) {
	now := time.Date(2026, 8, 16, 8, 0, 0, 0, time.UTC)
	task := &Task{
		ID:        "T1",
		GroupID:   "G1",
		VehicleID: "V1",
		Route:     Route{Waypoints: []Waypoint{{Lat: 38.0, Lng: 100.0}, {Lat: 38.0, Lng: 100.01}}},
	}
	task.Status = TaskStatusCreated
	for _, step := range []TaskStatus{TaskStatusAssigned, TaskStatusAccepted, TaskStatusInProgress, TaskStatusCompleted} {
		if err := task.Transition(step, now); err != nil {
			t.Fatalf("transition to %s: %v", step, err)
		}
	}
	if task.Status != TaskStatusCompleted {
		t.Fatalf("expected completed, got %s", task.Status)
	}
	if !task.EndedAt.Equal(now) {
		t.Fatalf("EndedAt not set to now")
	}
	if !task.IsClosed() {
		t.Fatal("completed task should be closed")
	}
}

func TestInvalidTaskTransition(t *testing.T) {
	now := time.Now()
	task := &Task{ID: "T1", Status: TaskStatusCreated}
	if err := task.Transition(TaskStatusCompleted, now); err == nil {
		t.Fatal("created->completed should be invalid")
	}
	if err := task.Transition(TaskStatusAssigned, now); err != nil {
		t.Fatalf("created->assigned should succeed: %v", err)
	}
	if err := task.Transition(TaskStatusCompleted, now); err == nil {
		t.Fatal("assigned->completed should be invalid (must accept then start)")
	}
	if err := task.Transition(TaskStatusAccepted, now); err != nil {
		t.Fatalf("assigned->accepted should succeed: %v", err)
	}
}

func TestMissedPatrolDetection(t *testing.T) {
	now := time.Now().UTC()
	task := &Task{
		ID:     "T1",
		Status: TaskStatusInProgress,
		Route:  Route{Waypoints: []Waypoint{{Lat: 38.0, Lng: 100.0}, {Lat: 38.0, Lng: 100.01}}},
	}
	task.AppendTrack(TrackPoint{Lat: 38.0006, Lng: 100.005, Time: now}) // ~66m north of route
	if task.Deviation <= MaxRouteDeviation {
		t.Fatalf("expected deviation > %v, got %v", MaxRouteDeviation, task.Deviation)
	}
	if !task.EvaluateMissed(now) {
		t.Fatal("expected task flagged as missed")
	}
	if task.Status != TaskStatusMissed {
		t.Fatalf("expected missed, got %s", task.Status)
	}
}

func TestPatrolWithinToleranceNotMissed(t *testing.T) {
	now := time.Now().UTC()
	task := &Task{
		ID:     "T1",
		Status: TaskStatusInProgress,
		Route:  Route{Waypoints: []Waypoint{{Lat: 38.0, Lng: 100.0}, {Lat: 38.0, Lng: 100.01}}},
	}
	task.AppendTrack(TrackPoint{Lat: 38.0, Lng: 100.005, Time: now}) // on route
	if task.Deviation > MaxRouteDeviation {
		t.Fatalf("expected deviation <= %v, got %v", MaxRouteDeviation, task.Deviation)
	}
	if task.EvaluateMissed(now) {
		t.Fatal("on-route task should not be missed")
	}
	if task.Status != TaskStatusInProgress {
		t.Fatalf("expected still in_progress, got %s", task.Status)
	}
}

func TestNearestDistanceToRoute(t *testing.T) {
	route := Route{Waypoints: []Waypoint{{Lat: 38.0, Lng: 100.0}, {Lat: 38.0, Lng: 100.01}}}
	onRoute := NearestDistanceToRoute(TrackPoint{Lat: 38.0, Lng: 100.005}, route)
	if onRoute > 5 {
		t.Fatalf("on-route point should be ~0m, got %v", onRoute)
	}
	offRoute := NearestDistanceToRoute(TrackPoint{Lat: 38.001, Lng: 100.005}, route)
	if offRoute < 100 {
		t.Fatalf("off-route point should be >100m, got %v", offRoute)
	}
}
