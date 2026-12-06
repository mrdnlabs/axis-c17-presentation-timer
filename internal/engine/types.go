// Package engine is the single command layer and runtime state machine. Manual
// UI, MCP and voice all call Execute; nothing else mutates agenda or runtime.
package engine

import (
	"fmt"
	"net/http"
	"time"

	"c17timer/internal/agenda"
)

// Role is the caller's privilege level, derived from the reverse-proxy path.
type Role int

// Roles in increasing privilege.
const (
	RoleNone Role = iota
	RolePublic
	RoleViewer
	RoleOperator
	RoleAdmin
)

func (r Role) String() string {
	switch r {
	case RolePublic:
		return "public"
	case RoleViewer:
		return "viewer"
	case RoleOperator:
		return "operator"
	case RoleAdmin:
		return "admin"
	}
	return "none"
}

// Origins of a command.
const (
	OriginUI     = "ui"
	OriginMCP    = "mcp"
	OriginVoice  = "voice"
	OriginSystem = "system"
)

// Actor identifies who issued a command.
type Actor struct {
	User   string `json:"user,omitempty"`
	Role   Role   `json:"-"`
	Origin string `json:"origin"`
	Client string `json:"client,omitempty"`
}

// Name returns a display name for the actor.
func (a Actor) Name() string {
	if a.User != "" {
		return a.User
	}
	switch a.Origin {
	case OriginVoice:
		return "voice"
	case OriginMCP:
		return "agent"
	case OriginSystem:
		return "system"
	}
	return "moderator"
}

// Error codes (stable API contract).
const (
	ErrBadRequest      = "bad_request"
	ErrUnauthorized    = "unauthorized"
	ErrForbidden       = "forbidden"
	ErrNotFound        = "not_found"
	ErrConflict        = "conflict"
	ErrStalePreview    = "stale_preview"
	ErrExpiredPreview  = "expired_preview"
	ErrInvalidRange    = "invalid_range"
	ErrAmbiguousTarget = "ambiguous_target"
	ErrAckRequired     = "ack_required"
	ErrRateLimited     = "rate_limited"
	ErrUnavailable     = "unavailable"
	ErrInternal        = "internal"
)

var errStatus = map[string]int{
	ErrBadRequest: http.StatusBadRequest, ErrUnauthorized: http.StatusUnauthorized, ErrForbidden: http.StatusForbidden,
	ErrNotFound: http.StatusNotFound, ErrConflict: http.StatusConflict, ErrStalePreview: http.StatusConflict,
	ErrExpiredPreview: http.StatusGone, ErrInvalidRange: http.StatusUnprocessableEntity,
	ErrAmbiguousTarget: http.StatusUnprocessableEntity, ErrAckRequired: http.StatusPreconditionRequired,
	ErrRateLimited: http.StatusTooManyRequests, ErrUnavailable: http.StatusServiceUnavailable, ErrInternal: http.StatusInternalServerError,
}

// Error is a command failure with a stable code.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details,omitempty"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// Status maps the code to an HTTP status.
func (e *Error) Status() int {
	if s, ok := errStatus[e.Code]; ok {
		return s
	}
	return http.StatusInternalServerError
}

func newErr(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// Slot runtime statuses.
const (
	StatusPending   = "pending"
	StatusActive    = "active"
	StatusCompleted = "completed" // ended at its deadline (or released after a hold)
	StatusAdvanced  = "advanced"  // ended by Next
	StatusMissed    = "missed"    // its window passed without it running
	StatusRemoved   = "removed"
)

// SlotRun records what actually happened to a slot.
type SlotRun struct {
	SlotID      string     `json:"slot_id"`
	Status      string     `json:"status"`
	ActualStart *time.Time `json:"actual_start,omitempty"`
	ActualEnd   *time.Time `json:"actual_end,omitempty"`
	Reason      string     `json:"reason,omitempty"`
	Manual      bool       `json:"manual,omitempty"`
}

// Activation is one period during which a slot is the current slot.
type Activation struct {
	ID        string    `json:"id"`
	SlotID    string    `json:"slot_id"`
	Since     time.Time `json:"since"`
	Manual    bool      `json:"manual"`
	Fired     []int     `json:"fired_cues"` // thresholds (seconds) fired or suppressed
	ZeroFired bool      `json:"zero_fired"`
}

func (a *Activation) fired(sec int) bool {
	for _, f := range a.Fired {
		if f == sec {
			return true
		}
	}
	return false
}

// Hold inhibits automatic handoff. SlotID "" holds an idle gap (no automatic start).
type Hold struct {
	SlotID    string    `json:"slot_id,omitempty"`
	Since     time.Time `json:"since"`
	Auto      bool      `json:"auto,omitempty"`
	Recovered bool      `json:"recovered,omitempty"`
}

// Ended remembers the last slot that finished (for the TIME linger on the display).
type Ended struct {
	SlotID string    `json:"slot_id"`
	At     time.Time `json:"at"`
	Reason string    `json:"reason"`
}

// Runtime is the persisted live-show state.
type Runtime struct {
	Armed        bool                `json:"armed"`
	ArmedAt      *time.Time          `json:"armed_at,omitempty"`
	DisarmReason string              `json:"disarm_reason,omitempty"`
	Current      *Activation         `json:"current,omitempty"`
	Hold         *Hold               `json:"hold,omitempty"`
	Muted        bool                `json:"muted"`
	History      map[string]*SlotRun `json:"history"`
	LastEnded    *Ended              `json:"last_ended,omitempty"`
}

func (r *Runtime) clone() *Runtime {
	c := *r
	if r.ArmedAt != nil {
		t := *r.ArmedAt
		c.ArmedAt = &t
	}
	if r.Current != nil {
		a := *r.Current
		a.Fired = append([]int(nil), r.Current.Fired...)
		c.Current = &a
	}
	if r.Hold != nil {
		h := *r.Hold
		c.Hold = &h
	}
	if r.LastEnded != nil {
		e := *r.LastEnded
		c.LastEnded = &e
	}
	c.History = make(map[string]*SlotRun, len(r.History))
	for k, v := range r.History {
		s := *v
		c.History[k] = &s
	}
	return &c
}

func (r *Runtime) status(id string) string {
	if run, ok := r.History[id]; ok {
		return run.Status
	}
	return StatusPending
}

func (r *Runtime) done(id string) bool {
	switch r.status(id) {
	case StatusCompleted, StatusAdvanced, StatusMissed, StatusRemoved:
		return true
	}
	return false
}

// ChangeRecord is one committed schedule change, kept for undo and audit.
type ChangeRecord struct {
	ID       string                  `json:"id"`
	Revision int64                   `json:"revision"`
	At       time.Time               `json:"at"`
	Actor    Actor                   `json:"actor"`
	Kind     string                  `json:"kind"`
	Summary  string                  `json:"summary"`
	Before   map[string]*agenda.Slot `json:"before"`
	After    map[string]*agenda.Slot `json:"after"`
	Undoes   string                  `json:"undoes,omitempty"`
	UndoneBy string                  `json:"undone_by,omitempty"`
}

// CueEvent asks the output layer to play a cue.
type CueEvent struct {
	ActivationID string    `json:"activation_id"`
	SlotID       string    `json:"slot_id"`
	Seconds      int       `json:"seconds"` // 0 = zero cue
	Clip         int       `json:"clip"`
	Level        string    `json:"level"`
	Muted        bool      `json:"muted"`
	At           time.Time `json:"at"`
}

// Notice is a recent event worth showing to the moderator.
type Notice struct {
	At       time.Time `json:"at"`
	Code     string    `json:"code"`
	Severity string    `json:"severity"` // info, warning, error
	Message  string    `json:"message"`
}
