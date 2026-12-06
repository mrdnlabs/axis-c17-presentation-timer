package agenda

import (
	"fmt"
	"sort"
	"time"
)

// NormalizeSelection expands whole slots into both endpoints, removes
// duplicates, checks that every slot exists and returns the endpoints ordered
// by time (start before end at equal times, then by slot order).
func NormalizeSelection(slots []Slot, endpoints []Endpoint, wholeSlots []string) ([]Endpoint, error) {
	set := make(map[Endpoint]bool)
	var out []Endpoint
	add := func(ep Endpoint) error {
		if !ep.Edge.Valid() {
			return Conflict{Code: CodeInvalidField, SlotIDs: idList(ep.SlotID), Message: fmt.Sprintf("Unknown edge %q (use start or end).", ep.Edge)}
		}
		if Find(slots, ep.SlotID) < 0 {
			return Conflict{Code: CodeNotFound, SlotIDs: idList(ep.SlotID), Message: fmt.Sprintf("No slot with id %q.", ep.SlotID)}
		}
		if !set[ep] {
			set[ep] = true
			out = append(out, ep)
		}
		return nil
	}
	for _, id := range wholeSlots {
		if err := add(Endpoint{SlotID: id, Edge: EdgeStart}); err != nil {
			return nil, err
		}
		if err := add(Endpoint{SlotID: id, Edge: EdgeEnd}); err != nil {
			return nil, err
		}
	}
	for _, ep := range endpoints {
		if err := add(ep); err != nil {
			return nil, err
		}
	}
	SortEndpoints(slots, out)
	return out, nil
}

// SortEndpoints orders endpoints by current time, start edges before end edges
// at the same instant, then by schedule order.
func SortEndpoints(slots []Slot, eps []Endpoint) {
	order := make(map[string]int, len(slots))
	sorted := CloneSlots(slots)
	SortSlots(sorted)
	for i, s := range sorted {
		order[s.ID] = i
	}
	at := func(ep Endpoint) time.Time { return slots[Find(slots, ep.SlotID)].At(ep.Edge) }
	sort.SliceStable(eps, func(i, j int) bool {
		ti, tj := at(eps[i]), at(eps[j])
		if !ti.Equal(tj) {
			return ti.Before(tj)
		}
		// An end at T belongs to an earlier slot than a start at T.
		if eps[i].Edge != eps[j].Edge {
			return eps[i].Edge == EdgeEnd
		}
		return order[eps[i].SlotID] < order[eps[j].SlotID]
	})
}

// ExpandFollowing returns the endpoints that "Shift following" adds to a
// selection: every endpoint later than the latest selected endpoint, plus
// starts at exactly that instant (an adjacent next slot). The returned list
// excludes endpoints already selected and is ordered by time.
func ExpandFollowing(slots []Slot, selected []Endpoint) []Endpoint {
	if len(selected) == 0 {
		return nil
	}
	in := make(map[Endpoint]bool, len(selected))
	var latest time.Time
	for i, ep := range selected {
		in[ep] = true
		idx := Find(slots, ep.SlotID)
		if idx < 0 {
			continue
		}
		t := slots[idx].At(ep.Edge)
		if i == 0 || t.After(latest) {
			latest = t
		}
	}
	var added []Endpoint
	for _, s := range slots {
		for _, e := range []Edge{EdgeStart, EdgeEnd} {
			ep := Endpoint{SlotID: s.ID, Edge: e}
			if in[ep] {
				continue
			}
			t := s.At(e)
			if t.After(latest) || (t.Equal(latest) && e == EdgeStart) {
				added = append(added, ep)
			}
		}
	}
	SortEndpoints(slots, added)
	return added
}

// Shift moves every endpoint in eps by delta. eps must be normalized.
func Shift(slots []Slot, eps []Endpoint, delta time.Duration) []Slot {
	out := CloneSlots(slots)
	for _, ep := range eps {
		i := Find(out, ep.SlotID)
		if i < 0 {
			continue
		}
		if ep.Edge == EdgeStart {
			out[i].Start = out[i].Start.Add(delta)
		} else {
			out[i].End = out[i].End.Add(delta)
		}
	}
	SortSlots(out)
	return out
}

// SetTimes sets one slot's start and/or end.
func SetTimes(slots []Slot, id string, start, end *time.Time) ([]Slot, error) {
	out := CloneSlots(slots)
	i := Find(out, id)
	if i < 0 {
		return nil, Conflict{Code: CodeNotFound, SlotIDs: idList(id), Message: fmt.Sprintf("No slot with id %q.", id)}
	}
	if start != nil {
		out[i].Start = *start
	}
	if end != nil {
		out[i].End = *end
	}
	SortSlots(out)
	return out, nil
}

// Insert adds a slot (assigning an ID when empty). Inserted slots have no baseline.
func Insert(slots []Slot, s Slot) ([]Slot, Slot) {
	if s.ID == "" {
		s.ID = NewID("s")
	}
	s.BaselineStart, s.BaselineEnd = nil, nil
	out := append(CloneSlots(slots), s)
	SortSlots(out)
	return out, s
}

// Remove deletes a slot.
func Remove(slots []Slot, id string) ([]Slot, error) {
	i := Find(slots, id)
	if i < 0 {
		return nil, Conflict{Code: CodeNotFound, SlotIDs: idList(id), Message: fmt.Sprintf("No slot with id %q.", id)}
	}
	out := CloneSlots(slots)
	out = append(out[:i], out[i+1:]...)
	return out, nil
}

// SlotPatch updates slot details; nil fields are left unchanged.
type SlotPatch struct {
	Title     *string   `json:"title,omitempty"`
	Presenter *string   `json:"presenter,omitempty"`
	Type      *SlotType `json:"type,omitempty"`
	Notes     *string   `json:"notes,omitempty"`
}

// Empty reports whether the patch changes nothing.
func (p SlotPatch) Empty() bool {
	return p.Title == nil && p.Presenter == nil && p.Type == nil && p.Notes == nil
}

// Update applies a patch to one slot.
func Update(slots []Slot, id string, p SlotPatch) ([]Slot, error) {
	out := CloneSlots(slots)
	i := Find(out, id)
	if i < 0 {
		return nil, Conflict{Code: CodeNotFound, SlotIDs: idList(id), Message: fmt.Sprintf("No slot with id %q.", id)}
	}
	if p.Title != nil {
		out[i].Title = *p.Title
	}
	if p.Presenter != nil {
		out[i].Presenter = *p.Presenter
	}
	if p.Type != nil {
		out[i].Type = *p.Type
	}
	if p.Notes != nil {
		out[i].Notes = *p.Notes
	}
	return out, nil
}

// EndpointChange is one boundary that moves.
type EndpointChange struct {
	SlotID string    `json:"slot_id"`
	Edge   Edge      `json:"edge"`
	From   time.Time `json:"from"`
	To     time.Time `json:"to"`
}

// SlotChange summarises how one slot changes.
type SlotChange struct {
	SlotID        string     `json:"slot_id"`
	Title         string     `json:"title"`
	Presenter     string     `json:"presenter,omitempty"`
	Kind          string     `json:"kind"` // moved, resized, details, added, removed
	BeforeStart   *time.Time `json:"before_start,omitempty"`
	BeforeEnd     *time.Time `json:"before_end,omitempty"`
	AfterStart    *time.Time `json:"after_start,omitempty"`
	AfterEnd      *time.Time `json:"after_end,omitempty"`
	DurationDelta int64      `json:"duration_delta_seconds"`
	Fields        []string   `json:"fields,omitempty"`
}

// Diff compares two schedules by slot ID.
func Diff(before, after []Slot) ([]EndpointChange, []SlotChange) {
	var eps []EndpointChange
	var changes []SlotChange
	bmap := make(map[string]Slot, len(before))
	for _, s := range before {
		bmap[s.ID] = s
	}
	amap := make(map[string]Slot, len(after))
	for _, s := range after {
		amap[s.ID] = s
	}
	tp := func(t time.Time) *time.Time { return &t }
	for _, a := range after {
		b, ok := bmap[a.ID]
		if !ok {
			changes = append(changes, SlotChange{SlotID: a.ID, Title: a.Title, Presenter: a.Presenter, Kind: "added",
				AfterStart: tp(a.Start), AfterEnd: tp(a.End), DurationDelta: int64(a.Duration() / time.Second)})
			continue
		}
		if SameSlot(a, b) {
			continue
		}
		sc := SlotChange{SlotID: a.ID, Title: a.Title, Presenter: a.Presenter,
			BeforeStart: tp(b.Start), BeforeEnd: tp(b.End), AfterStart: tp(a.Start), AfterEnd: tp(a.End),
			DurationDelta: int64((a.Duration() - b.Duration()) / time.Second)}
		startMoved, endMoved := !a.Start.Equal(b.Start), !a.End.Equal(b.End)
		if startMoved {
			eps = append(eps, EndpointChange{SlotID: a.ID, Edge: EdgeStart, From: b.Start, To: a.Start})
		}
		if endMoved {
			eps = append(eps, EndpointChange{SlotID: a.ID, Edge: EdgeEnd, From: b.End, To: a.End})
		}
		switch {
		case startMoved && endMoved && a.Duration() == b.Duration():
			sc.Kind = "moved"
		case startMoved || endMoved:
			sc.Kind = "resized"
		default:
			sc.Kind = "details"
		}
		if a.Title != b.Title {
			sc.Fields = append(sc.Fields, "title")
		}
		if a.Presenter != b.Presenter {
			sc.Fields = append(sc.Fields, "presenter")
		}
		if a.Type != b.Type {
			sc.Fields = append(sc.Fields, "type")
		}
		if a.Notes != b.Notes {
			sc.Fields = append(sc.Fields, "notes")
		}
		changes = append(changes, sc)
	}
	for _, b := range before {
		if _, ok := amap[b.ID]; !ok {
			changes = append(changes, SlotChange{SlotID: b.ID, Title: b.Title, Presenter: b.Presenter, Kind: "removed",
				BeforeStart: tp(b.Start), BeforeEnd: tp(b.End), DurationDelta: -int64(b.Duration() / time.Second)})
		}
	}
	sort.SliceStable(eps, func(i, j int) bool { return eps[i].From.Before(eps[j].From) })
	return eps, changes
}

// Restore reverts the slots touched by an earlier change. before/after are the
// recorded versions of those slots (nil = did not exist). It refuses when any
// of those slots changed again since (they no longer match after).
func Restore(current []Slot, before, after map[string]*Slot) ([]Slot, []Conflict) {
	var conflicts []Conflict
	ids := make([]string, 0, len(after))
	for id := range after {
		ids = append(ids, id)
	}
	for id := range before {
		if _, ok := after[id]; !ok {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		want := after[id]
		i := Find(current, id)
		switch {
		case want == nil && i >= 0:
			conflicts = append(conflicts, Conflict{Code: CodeSuperseded, SlotIDs: []string{id},
				Message: fmt.Sprintf("%s was added again after this edit; undo would remove it.", current[i].Label())})
		case want != nil && i < 0:
			conflicts = append(conflicts, Conflict{Code: CodeSuperseded, SlotIDs: []string{id},
				Message: fmt.Sprintf("%s was removed after this edit; undo cannot restore it safely.", want.Label())})
		case want != nil && !SameSlot(current[i], *want):
			conflicts = append(conflicts, Conflict{Code: CodeSuperseded, SlotIDs: []string{id},
				Message: fmt.Sprintf("%s was changed again after this edit; undo would overwrite that change.", current[i].Label())})
		}
	}
	if len(conflicts) > 0 {
		return nil, conflicts
	}
	out := CloneSlots(current)
	for _, id := range ids {
		i := Find(out, id)
		prev := before[id]
		switch {
		case prev == nil && i >= 0:
			out = append(out[:i], out[i+1:]...)
		case prev != nil && i >= 0:
			out[i] = CloneSlots([]Slot{*prev})[0]
		case prev != nil && i < 0:
			out = append(out, CloneSlots([]Slot{*prev})[0])
		}
	}
	SortSlots(out)
	return out, nil
}
