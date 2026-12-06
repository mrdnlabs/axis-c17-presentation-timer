package agenda

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// Conflict codes reported by validation and edit operations.
const (
	CodeOverlap      = "overlap"
	CodeNonPositive  = "non_positive_duration"
	CodeTooLong      = "too_long"
	CodeLocked       = "locked"
	CodeNotFound     = "not_found"
	CodeDuplicateID  = "duplicate_id"
	CodeInvalidField = "invalid_field"
	CodeSuperseded   = "superseded"
)

// Field limits (bounded payloads).
const (
	MaxSlots        = 500
	MaxTitleLen     = 200
	MaxPresenterLen = 120
	MaxNotesLen     = 2000
	MaxSlotDuration = 24 * time.Hour
)

// Conflict explains why a schedule (or a proposed one) is invalid.
type Conflict struct {
	Code    string   `json:"code"`
	SlotIDs []string `json:"slot_ids,omitempty"`
	Message string   `json:"message"`
}

func (c Conflict) Error() string { return c.Message }

// ValidateSlotFields checks per-slot text fields and type.
func ValidateSlotFields(s Slot) []Conflict {
	var out []Conflict
	bad := func(msg string) {
		out = append(out, Conflict{Code: CodeInvalidField, SlotIDs: idList(s.ID), Message: msg})
	}
	if strings.TrimSpace(s.Title) == "" {
		bad("Title is required.")
	}
	if utf8.RuneCountInString(s.Title) > MaxTitleLen {
		bad(fmt.Sprintf("Title is longer than %d characters.", MaxTitleLen))
	}
	if utf8.RuneCountInString(s.Presenter) > MaxPresenterLen {
		bad(fmt.Sprintf("Presenter is longer than %d characters.", MaxPresenterLen))
	}
	if utf8.RuneCountInString(s.Notes) > MaxNotesLen {
		bad(fmt.Sprintf("Notes are longer than %d characters.", MaxNotesLen))
	}
	if !utf8.ValidString(s.Title) || !utf8.ValidString(s.Presenter) || !utf8.ValidString(s.Notes) {
		bad("Text must be valid UTF-8.")
	}
	switch s.Type {
	case TypeTalk, TypeBreak, TypeQA, TypeOther:
	default:
		bad(fmt.Sprintf("Unknown slot type %q.", s.Type))
	}
	return out
}

func idList(id string) []string {
	if id == "" {
		return nil
	}
	return []string{id}
}

// Validate checks a whole schedule: field limits, positive durations, no
// overlaps (gaps are fine), unique IDs. slots need not be sorted.
func Validate(slots []Slot, loc *time.Location) []Conflict {
	var out []Conflict
	if len(slots) > MaxSlots {
		out = append(out, Conflict{Code: CodeInvalidField, Message: fmt.Sprintf("An agenda may hold at most %d slots.", MaxSlots)})
	}
	seen := make(map[string]bool, len(slots))
	for _, s := range slots {
		if s.ID == "" || seen[s.ID] {
			out = append(out, Conflict{Code: CodeDuplicateID, SlotIDs: idList(s.ID), Message: fmt.Sprintf("Slot id %q is missing or duplicated.", s.ID)})
		}
		seen[s.ID] = true
		out = append(out, ValidateSlotFields(s)...)
		if !s.End.After(s.Start) {
			out = append(out, Conflict{
				Code:    CodeNonPositive,
				SlotIDs: []string{s.ID},
				Message: fmt.Sprintf("%s would end at or before its start.", s.LabelAt(loc)),
			})
		} else if s.Duration() > MaxSlotDuration {
			out = append(out, Conflict{
				Code:    CodeTooLong,
				SlotIDs: []string{s.ID},
				Message: fmt.Sprintf("%s would last longer than 24 hours.", s.Label()),
			})
		}
	}
	sorted := CloneSlots(slots)
	SortSlots(sorted)
	for i := range sorted {
		a := sorted[i]
		if !a.End.After(a.Start) {
			continue // already reported; overlap math is meaningless
		}
		for j := i + 1; j < len(sorted); j++ {
			b := sorted[j]
			if !b.Start.Before(a.End) {
				break
			}
			if !b.End.After(b.Start) {
				continue
			}
			out = append(out, Conflict{
				Code:    CodeOverlap,
				SlotIDs: []string{a.ID, b.ID},
				Message: fmt.Sprintf("%s would overlap %s.", a.LabelAt(loc), b.LabelAt(loc)),
			})
		}
	}
	return out
}

// SameSlot reports whether two slots are identical in every stored field.
func SameSlot(a, b Slot) bool {
	return a.ID == b.ID && a.Title == b.Title && a.Presenter == b.Presenter && a.Type == b.Type &&
		a.Notes == b.Notes && a.Start.Equal(b.Start) && a.End.Equal(b.End) &&
		sameTimePtr(a.BaselineStart, b.BaselineStart) && sameTimePtr(a.BaselineEnd, b.BaselineEnd)
}

func sameTimePtr(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}
