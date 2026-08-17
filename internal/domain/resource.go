package domain

import (
	"errors"
	"fmt"
	"time"
)

// MaterialStatus represents whether a lendable item is in stock or lent out.
type MaterialStatus string

const (
	MaterialAvailable  MaterialStatus = "available"
	MaterialCheckedOut MaterialStatus = "checked_out"
)

// Material is a lendable item such as a radio (对讲机) or first-aid kit (急救包).
type Material struct {
	ID           string         `json:"id"`
	Name         string         `json:"name"`
	Status       MaterialStatus `json:"status"`
	BorrowerID   string         `json:"borrower_id"`
	CheckedOutAt time.Time      `json:"checked_out_at"`
}

// MaterialBusyError indicates a material is already lent to someone.
type MaterialBusyError struct {
	ID       string
	Borrower string
}

func (e MaterialBusyError) Error() string {
	return fmt.Sprintf("material %s already checked out by %s", e.ID, e.Borrower)
}

// Checkout registers a borrower for a material (出库登记领用人).
func (m *Material) Checkout(borrowerID string, at time.Time) error {
	if m.Status == MaterialCheckedOut {
		return MaterialBusyError{ID: m.ID, Borrower: m.BorrowerID}
	}
	if borrowerID == "" {
		return errors.New("material: empty borrower")
	}
	m.Status = MaterialCheckedOut
	m.BorrowerID = borrowerID
	m.CheckedOutAt = at
	return nil
}

// Return writes off a checkout, verifying the borrower when supplied (归还核销).
func (m *Material) Return(borrowerID string) error {
	if m.Status != MaterialCheckedOut {
		return errors.New("material: not checked out")
	}
	if borrowerID != "" && m.BorrowerID != "" && m.BorrowerID != borrowerID {
		return fmt.Errorf("material: borrower mismatch %s != %s", borrowerID, m.BorrowerID)
	}
	m.Status = MaterialAvailable
	m.BorrowerID = ""
	m.CheckedOutAt = time.Time{}
	return nil
}

// Occupation is a vehicle time-slot reservation.
type Occupation struct {
	VehicleID   string    `json:"vehicle_id"`
	GroupID     string    `json:"group_id"`
	Start       time.Time `json:"start"`
	End         time.Time `json:"end"`
	SubmittedAt time.Time `json:"submitted_at"`
}

// Overlaps reports whether two occupations share any time window.
func (o Occupation) Overlaps(other Occupation) bool {
	return o.Start.Before(other.End) && other.Start.Before(o.End)
}

// ReservationDecision captures the outcome of a reservation attempt.
type ReservationDecision struct {
	Granted         bool         `json:"granted"`
	Conflict        *Occupation  `json:"conflict,omitempty"`
	Evicted         []Occupation `json:"evicted,omitempty"`
	Recommendations []string     `json:"recommendations,omitempty"`
}
