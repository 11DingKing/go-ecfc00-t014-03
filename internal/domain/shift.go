package domain

import (
	"errors"
	"time"
)

// ShiftStatus represents whether a duty period is active or handed over.
type ShiftStatus string

const (
	ShiftActive     ShiftStatus = "active"
	ShiftHandedOver ShiftStatus = "handed_over"
)

// OpenEvent is an unclosed item that must be transferred at handover,
// annotated with a responsible owner (责任人) and the next step (下一步措施).
type OpenEvent struct {
	EventID     string `json:"event_id"`
	Kind        string `json:"kind"`
	Description string `json:"description"`
	Responsible string `json:"responsible"`
	NextStep    string `json:"next_step"`
}

// Shift represents a duty period and its handover to the next officer.
type Shift struct {
	ID         string      `json:"id"`
	Outgoing   string      `json:"outgoing"`
	Incoming   string      `json:"incoming"`
	StartedAt  time.Time   `json:"started_at"`
	EndedAt    time.Time   `json:"ended_at"`
	OpenEvents []OpenEvent `json:"open_events"`
	Status     ShiftStatus `json:"status"`
}

// ErrHandoverIncomplete is returned when an open event lacks ownership or a next step.
type ErrHandoverIncomplete struct {
	EventID string
	Reason  string
}

func (e ErrHandoverIncomplete) Error() string {
	return "shift: open event " + e.EventID + " " + e.Reason
}

// PrepareHandover validates that every open event has an owner and next step,
// then transfers the shift to the incoming officer.
func (s *Shift) PrepareHandover(incoming string, events []OpenEvent, now time.Time) error {
	if s.Status != ShiftActive {
		return errors.New("shift: not active")
	}
	if incoming == "" {
		return errors.New("shift: incoming officer required")
	}
	for _, e := range events {
		if e.Responsible == "" {
			return ErrHandoverIncomplete{EventID: e.EventID, Reason: "has no responsible owner"}
		}
		if e.NextStep == "" {
			return ErrHandoverIncomplete{EventID: e.EventID, Reason: "has no next step"}
		}
	}
	s.Incoming = incoming
	s.OpenEvents = append(s.OpenEvents, events...)
	s.Status = ShiftHandedOver
	s.EndedAt = now
	return nil
}

// IsHandedOver reports whether the shift was transferred.
func (s *Shift) IsHandedOver() bool {
	return s.Status == ShiftHandedOver
}
