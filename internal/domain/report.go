package domain

import (
	"errors"
	"time"
)

// ReportType categorizes an anomaly report.
type ReportType string

const (
	ReportTypeFire            ReportType = "fire"
	ReportTypeWildlifeAnomaly ReportType = "wildlife_anomaly"
	ReportTypeOther           ReportType = "other"
)

// ReportStatus is the lifecycle of a report.
type ReportStatus string

const (
	ReportStatusSubmitted    ReportStatus = "submitted"
	ReportStatusAcknowledged ReportStatus = "acknowledged"
	ReportStatusEscalated    ReportStatus = "escalated"
	ReportStatusResolved     ReportStatus = "resolved"
)

// ReportSLA is the maximum allowed delay between an incident and its report (30 minutes).
const ReportSLA = 30 * time.Minute

// Report records a fire or wildlife anomaly observation.
type Report struct {
	EventID     string       `json:"event_id"`
	Type        ReportType   `json:"type"`
	TaskID      string       `json:"task_id"`
	ReporterID  string       `json:"reporter_id"`
	Content     string       `json:"content"`
	Latitude    float64      `json:"latitude"`
	Longitude   float64      `json:"longitude"`
	EventTime   time.Time    `json:"event_time"`
	ReportedAt  time.Time    `json:"reported_at"`
	ReceivedAt  time.Time    `json:"received_at"`
	Status      ReportStatus `json:"status"`
	SLABreached bool         `json:"sla_breached"`
}

// SLARequired reports whether a type is subject to the 30-minute rule.
func (t ReportType) SLARequired() bool {
	return t == ReportTypeFire || t == ReportTypeWildlifeAnomaly
}

// CheckSLA sets SLABreached when the report exceeded the 30-minute window.
func (r *Report) CheckSLA() bool {
	if !r.Type.SLARequired() || r.ReportedAt.IsZero() || r.EventTime.IsZero() {
		r.SLABreached = false
		return false
	}
	r.SLABreached = r.ReportedAt.Sub(r.EventTime) > ReportSLA
	return r.SLABreached
}

// Validate checks report consistency.
func (r *Report) Validate() error {
	if r.EventID == "" {
		return errors.New("report: empty event id")
	}
	if r.Type == "" {
		return errors.New("report: empty type")
	}
	if r.ReporterID == "" {
		return errors.New("report: empty reporter")
	}
	if !r.EventTime.IsZero() && !r.ReportedAt.IsZero() && r.ReportedAt.Before(r.EventTime) {
		return errors.New("report: reported before event")
	}
	return nil
}

// allowedReportTransitions defines the legal lifecycle edges.
var allowedReportTransitions = map[ReportStatus]map[ReportStatus]struct{}{
	ReportStatusSubmitted:    {ReportStatusAcknowledged: {}, ReportStatusEscalated: {}, ReportStatusResolved: {}},
	ReportStatusAcknowledged: {ReportStatusResolved: {}, ReportStatusEscalated: {}},
	ReportStatusEscalated:    {ReportStatusAcknowledged: {}, ReportStatusResolved: {}},
}

// ErrInvalidReportTransition is returned when a report status change is illegal.
type ErrInvalidReportTransition struct {
	From ReportStatus
	To   ReportStatus
}

func (e ErrInvalidReportTransition) Error() string {
	return "report: invalid transition " + string(e.From) + " -> " + string(e.To)
}

// Transition moves the report through its lifecycle.
func (r *Report) Transition(to ReportStatus) error {
	if r.Status == to {
		return nil
	}
	dests, ok := allowedReportTransitions[r.Status]
	if !ok {
		return ErrInvalidReportTransition{From: r.Status, To: to}
	}
	if _, ok := dests[to]; !ok {
		return ErrInvalidReportTransition{From: r.Status, To: to}
	}
	r.Status = to
	return nil
}

// IsClosed reports whether the report has been resolved.
func (r *Report) IsClosed() bool {
	return r.Status == ReportStatusResolved
}

// StatusRank orders statuses so merges can keep the most progressed one.
func StatusRank(s ReportStatus) int {
	switch s {
	case ReportStatusSubmitted:
		return 1
	case ReportStatusAcknowledged, ReportStatusEscalated:
		return 2
	case ReportStatusResolved:
		return 3
	}
	return 0
}
