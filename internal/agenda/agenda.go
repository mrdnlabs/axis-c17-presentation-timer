// Package agenda holds the pure schedule model: slots, endpoints, validation
// and edit operations. Nothing here performs I/O or reads the clock.
package agenda

import (
	"crypto/rand"
	"encoding/base32"
	"fmt"
	"sort"
	"strings"
	"time"
	_ "time/tzdata" // the device may not ship a zoneinfo database
)

// SlotType classifies a slot.
type SlotType string

// Slot types accepted by v1.
const (
	TypeTalk  SlotType = "talk"
	TypeBreak SlotType = "break"
	TypeQA    SlotType = "qa"
	TypeOther SlotType = "other"
)

// ParseType maps user input to a SlotType. ok is false for unknown values.
func ParseType(s string) (SlotType, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "talk", "presentation", "session", "keynote":
		return TypeTalk, true
	case "break", "lunch", "coffee", "coffee break":
		return TypeBreak, true
	case "qa", "q&a", "q & a", "questions":
		return TypeQA, true
	case "other":
		return TypeOther, true
	}
	return TypeOther, false
}

// Edge names one boundary of a slot.
type Edge string

// Slot edges.
const (
	EdgeStart Edge = "start"
	EdgeEnd   Edge = "end"
)

// Valid reports whether e is a known edge.
func (e Edge) Valid() bool { return e == EdgeStart || e == EdgeEnd }

// Endpoint is one boundary of one slot.
type Endpoint struct {
	SlotID string `json:"slot_id"`
	Edge   Edge   `json:"edge"`
}

func (e Endpoint) String() string { return e.SlotID + ":" + string(e.Edge) }

// Slot is one agenda item. Start/End are the edited schedule; Baseline* keep
// the imported times and are never changed by edits (nil for slots added later).
type Slot struct {
	ID            string     `json:"id"`
	Title         string     `json:"title"`
	Presenter     string     `json:"presenter,omitempty"`
	Type          SlotType   `json:"type"`
	Notes         string     `json:"notes,omitempty"`
	Start         time.Time  `json:"start"`
	End           time.Time  `json:"end"`
	BaselineStart *time.Time `json:"baseline_start,omitempty"`
	BaselineEnd   *time.Time `json:"baseline_end,omitempty"`
}

// Duration returns End-Start.
func (s Slot) Duration() time.Duration { return s.End.Sub(s.Start) }

// At returns the time of the given edge.
func (s Slot) At(e Edge) time.Time {
	if e == EdgeStart {
		return s.Start
	}
	return s.End
}

// Contains reports whether t is inside [Start, End).
func (s Slot) Contains(t time.Time) bool { return !t.Before(s.Start) && t.Before(s.End) }

// Label is a short human description used in messages: title plus presenter.
func (s Slot) Label() string {
	if s.Presenter != "" && !strings.Contains(strings.ToLower(s.Title), strings.ToLower(s.Presenter)) {
		return fmt.Sprintf("%q (%s)", s.Title, s.Presenter)
	}
	return fmt.Sprintf("%q", s.Title)
}

// LabelAt is Label plus the time range: `"Title" (Presenter, 10:50–11:20)`.
func (s Slot) LabelAt(loc *time.Location) string {
	if s.Presenter != "" && !strings.Contains(strings.ToLower(s.Title), strings.ToLower(s.Presenter)) {
		return fmt.Sprintf("%q (%s, %s)", s.Title, s.Presenter, Span(s, loc))
	}
	return fmt.Sprintf("%q (%s)", s.Title, Span(s, loc))
}

// Agenda is one day's schedule.
type Agenda struct {
	ID         string    `json:"id"`
	Label      string    `json:"label"`
	Date       string    `json:"date,omitempty"`
	TimeZone   string    `json:"time_zone"`
	Slots      []Slot    `json:"slots"`
	ImportedAt time.Time `json:"imported_at"`
	Source     string    `json:"source,omitempty"`
}

// Location returns the agenda's time zone. An invalid zone falls back to UTC;
// imports reject invalid zones, so the fallback only protects old state files.
func (a *Agenda) Location() *time.Location {
	if a == nil {
		return time.UTC
	}
	loc, err := time.LoadLocation(a.TimeZone)
	if err != nil {
		return time.UTC
	}
	return loc
}

// Clone returns a deep copy.
func (a *Agenda) Clone() *Agenda {
	if a == nil {
		return nil
	}
	c := *a
	c.Slots = CloneSlots(a.Slots)
	return &c
}

// CloneSlots deep-copies a slot slice.
func CloneSlots(in []Slot) []Slot {
	out := make([]Slot, len(in))
	for i, s := range in {
		out[i] = s
		if s.BaselineStart != nil {
			t := *s.BaselineStart
			out[i].BaselineStart = &t
		}
		if s.BaselineEnd != nil {
			t := *s.BaselineEnd
			out[i].BaselineEnd = &t
		}
	}
	return out
}

// Find returns the index of the slot with id, or -1.
func Find(slots []Slot, id string) int {
	for i := range slots {
		if slots[i].ID == id {
			return i
		}
	}
	return -1
}

// SortSlots orders slots by start time, then end time, then ID (stable, deterministic).
func SortSlots(slots []Slot) {
	sort.SliceStable(slots, func(i, j int) bool {
		a, b := slots[i], slots[j]
		if !a.Start.Equal(b.Start) {
			return a.Start.Before(b.Start)
		}
		if !a.End.Equal(b.End) {
			return a.End.Before(b.End)
		}
		return a.ID < b.ID
	})
}

var idEncoding = base32.NewEncoding("abcdefghijkmnpqrstuvwxyz23456789").WithPadding(base32.NoPadding)

// NewID returns a random identifier with the given prefix, e.g. "s_k3m9x2qa".
func NewID(prefix string) string {
	var b [5]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("crypto/rand failed: " + err.Error())
	}
	return prefix + "_" + idEncoding.EncodeToString(b[:])
}

// Clock formats t as HH:MM in loc.
func Clock(t time.Time, loc *time.Location) string { return t.In(loc).Format("15:04") }

// Span formats a slot's time range as "HH:MM–HH:MM" in loc.
func Span(s Slot, loc *time.Location) string {
	return Clock(s.Start, loc) + "–" + Clock(s.End, loc)
}

// FormatDelta renders a signed duration as "+5 min", "-90 s", "+1 h 5 min".
func FormatDelta(d time.Duration) string {
	sign := "+"
	if d < 0 {
		sign = "-"
		d = -d
	}
	if d%time.Minute != 0 {
		if d < time.Minute {
			return fmt.Sprintf("%s%d s", sign, int64(d/time.Second))
		}
		return fmt.Sprintf("%s%d min %d s", sign, int64(d/time.Minute), int64((d%time.Minute)/time.Second))
	}
	m := int64(d / time.Minute)
	if m >= 60 {
		if m%60 == 0 {
			return fmt.Sprintf("%s%d h", sign, m/60)
		}
		return fmt.Sprintf("%s%d h %d min", sign, m/60, m%60)
	}
	return fmt.Sprintf("%s%d min", sign, m)
}
