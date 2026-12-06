package engine

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"c17timer/internal/agenda"
	"c17timer/internal/clock"
)

// Change kinds.
const (
	KindShift    = "shift"
	KindSetTimes = "set_times"
	KindInsert   = "insert_slot"
	KindRemove   = "remove_slot"
	KindUpdate   = "update_slot"
	KindUndo     = "undo"
)

// EndpointRef names a slot boundary; Slot is an ID or a title/presenter query.
type EndpointRef struct {
	Slot string `json:"slot"`
	Edge string `json:"edge"`
}

// ChangeRequest is the input of preview_change.
type ChangeRequest struct {
	Kind             string        `json:"kind"`
	Slots            []string      `json:"slots,omitempty"`
	Endpoints        []EndpointRef `json:"endpoints,omitempty"`
	DeltaMinutes     *float64      `json:"delta_minutes,omitempty"`
	DeltaSeconds     *int64        `json:"delta_seconds,omitempty"`
	IncludeFollowing bool          `json:"include_following,omitempty"`
	Slot             string        `json:"slot,omitempty"`
	Start            string        `json:"start,omitempty"`
	End              string        `json:"end,omitempty"`
	Title            *string       `json:"title,omitempty"`
	Presenter        *string       `json:"presenter,omitempty"`
	Type             *string       `json:"type,omitempty"`
	Notes            *string       `json:"notes,omitempty"`
	ChangeID         string        `json:"change_id,omitempty"`
}

// Operation is a normalized, deterministic change.
type Operation struct {
	Kind             string            `json:"kind"`
	Endpoints        []agenda.Endpoint `json:"endpoints,omitempty"`
	AddedByFollowing []agenda.Endpoint `json:"added_by_following,omitempty"`
	DeltaSeconds     int64             `json:"delta_seconds,omitempty"`
	SlotID           string            `json:"slot_id,omitempty"`
	Start            *time.Time        `json:"start,omitempty"`
	End              *time.Time        `json:"end,omitempty"`
	NewSlot          *agenda.Slot      `json:"new_slot,omitempty"`
	Patch            *agenda.SlotPatch `json:"patch,omitempty"`
	UndoOf           string            `json:"undo_of,omitempty"`
}

// Warning is a consequence the moderator should see; RequiresAck warnings
// must be acknowledged by code in apply_change.
type Warning struct {
	Code        string `json:"code"`
	Message     string `json:"message"`
	RequiresAck bool   `json:"requires_ack"`
}

// EndpointView is one moving boundary with local times for display.
type EndpointView struct {
	SlotID    string      `json:"slot_id"`
	Title     string      `json:"title"`
	Edge      agenda.Edge `json:"edge"`
	From      time.Time   `json:"from"`
	To        time.Time   `json:"to"`
	FromLocal string      `json:"from_local"`
	ToLocal   string      `json:"to_local"`
}

// Preview is the result of preview_change. It never changes state.
type Preview struct {
	Valid            bool                `json:"valid"`
	Token            string              `json:"preview_token,omitempty"`
	ExpiresAt        *time.Time          `json:"expires_at,omitempty"`
	ExpectedRevision int64               `json:"expected_revision"`
	Operation        Operation           `json:"operation"`
	Summary          string              `json:"summary"`
	Readback         string              `json:"readback"`
	EndpointChanges  []EndpointView      `json:"endpoint_changes"`
	SlotChanges      []agenda.SlotChange `json:"slot_changes"`
	Conflicts        []agenda.Conflict   `json:"conflicts"`
	Warnings         []Warning           `json:"warnings"`
}

type storedPreview struct {
	p        *Preview
	op       Operation
	revision int64
	expires  time.Time
	actor    Actor
}

// ApplyRequest is the input of apply_change.
type ApplyRequest struct {
	PreviewToken     string   `json:"preview_token"`
	ExpectedRevision *int64   `json:"expected_revision,omitempty"`
	RequestID        string   `json:"request_id,omitempty"`
	Acknowledge      []string `json:"acknowledge,omitempty"`
}

// UndoRequest is the input of undo_change.
type UndoRequest struct {
	ChangeID         string   `json:"change_id,omitempty"`
	ExpectedRevision *int64   `json:"expected_revision,omitempty"`
	RequestID        string   `json:"request_id,omitempty"`
	Acknowledge      []string `json:"acknowledge,omitempty"`
}

// CommitResult is returned by apply_change and undo_change.
type CommitResult struct {
	Status   string         `json:"status"`
	ChangeID string         `json:"change_id"`
	Revision int64          `json:"revision"`
	Summary  string         `json:"summary"`
	Readback string         `json:"readback"`
	Runtime  RuntimeView    `json:"runtime"`
	Change   *ChangeSummary `json:"change"`
}

// resolveLocked turns an ID or a title/presenter query into a slot ID.
func (e *Engine) resolveLocked(refText string) (string, *Error) {
	q := strings.TrimSpace(refText)
	if q == "" {
		return "", newErr(ErrBadRequest, "A slot reference is empty.")
	}
	if agenda.Find(e.agenda.Slots, q) >= 0 {
		return q, nil
	}
	matches := e.matchLocked(q)
	switch {
	case len(matches) == 1:
		return matches[0].SlotID, nil
	case len(matches) == 0:
		return "", newErr(ErrNotFound, "No slot matches %q.", q)
	}
	err := newErr(ErrAmbiguousTarget, "%q matches %d slots; ask which one is meant.", q, len(matches))
	err.Details = map[string]any{"query": q, "candidates": matches}
	return "", err
}

// matchLocked finds slots by exact title/presenter, then by word prefix.
func (e *Engine) matchLocked(q string) []SlotRef {
	lq := strings.ToLower(strings.TrimSpace(q))
	var exact, partial []SlotRef
	for _, s := range e.agenda.Slots {
		t, p := strings.ToLower(s.Title), strings.ToLower(s.Presenter)
		if t == lq || (p != "" && p == lq) {
			exact = append(exact, *ref(s))
			continue
		}
		if wordMatch(t, lq) || wordMatch(p, lq) {
			partial = append(partial, *ref(s))
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return partial
}

// wordMatch reports whether every word of q starts some word of text.
func wordMatch(text, q string) bool {
	if text == "" || q == "" {
		return false
	}
	words := strings.FieldsFunc(text, func(r rune) bool { return r == ' ' || r == '-' || r == '&' || r == ',' || r == ':' || r == '/' })
	for _, qw := range strings.Fields(q) {
		found := false
		for _, w := range words {
			if strings.HasPrefix(w, qw) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func (e *Engine) buildOperationLocked(req ChangeRequest) (Operation, *Error) {
	if e.agenda == nil {
		return Operation{}, newErr(ErrConflict, "No agenda is loaded.")
	}
	loc := e.locLocked()
	op := Operation{Kind: req.Kind}
	slotByRef := func(r string) (agenda.Slot, *Error) {
		id, err := e.resolveLocked(r)
		if err != nil {
			return agenda.Slot{}, err
		}
		s, _ := e.slotLocked(id)
		return s, nil
	}
	switch req.Kind {
	case KindShift:
		if req.DeltaMinutes != nil && req.DeltaSeconds != nil {
			return op, newErr(ErrBadRequest, "Give delta_minutes or delta_seconds, not both.")
		}
		switch {
		case req.DeltaSeconds != nil:
			op.DeltaSeconds = *req.DeltaSeconds
		case req.DeltaMinutes != nil:
			if math.IsNaN(*req.DeltaMinutes) || math.IsInf(*req.DeltaMinutes, 0) {
				return op, newErr(ErrBadRequest, "delta_minutes is not a number.")
			}
			op.DeltaSeconds = int64(math.Round(*req.DeltaMinutes * 60))
		default:
			return op, newErr(ErrBadRequest, "A shift needs delta_minutes or delta_seconds.")
		}
		if op.DeltaSeconds == 0 {
			return op, newErr(ErrBadRequest, "The shift delta must not be zero.")
		}
		if op.DeltaSeconds > 12*3600 || op.DeltaSeconds < -12*3600 {
			return op, newErr(ErrInvalidRange, "Shifts are limited to ±12 hours.")
		}
		var whole []string
		for _, r := range req.Slots {
			s, err := slotByRef(r)
			if err != nil {
				return op, err
			}
			whole = append(whole, s.ID)
		}
		var eps []agenda.Endpoint
		for _, r := range req.Endpoints {
			s, err := slotByRef(r.Slot)
			if err != nil {
				return op, err
			}
			eps = append(eps, agenda.Endpoint{SlotID: s.ID, Edge: agenda.Edge(strings.ToLower(strings.TrimSpace(r.Edge)))})
		}
		norm, nerr := agenda.NormalizeSelection(e.agenda.Slots, eps, whole)
		if nerr != nil {
			return op, conflictErr(nerr)
		}
		if len(norm) == 0 {
			return op, newErr(ErrBadRequest, "Select at least one slot or endpoint to shift.")
		}
		op.Endpoints = norm
		if req.IncludeFollowing {
			op.AddedByFollowing = agenda.ExpandFollowing(e.agenda.Slots, norm)
		}
	case KindSetTimes:
		s, err := slotByRef(req.Slot)
		if err != nil {
			return op, err
		}
		op.SlotID = s.ID
		hint := s.Start.In(loc).Format("2006-01-02")
		if req.Start == "" && req.End == "" {
			return op, newErr(ErrBadRequest, "Give a new start and/or end.")
		}
		if req.Start != "" {
			t, perr := agenda.ParseLocalTime(req.Start, hint, loc)
			if perr != nil {
				return op, newErr(ErrBadRequest, "Start: %v", perr)
			}
			op.Start = &t
		}
		if req.End != "" {
			endHint := s.End.In(loc).Format("2006-01-02")
			t, perr := agenda.ParseLocalTime(req.End, endHint, loc)
			if perr != nil {
				return op, newErr(ErrBadRequest, "End: %v", perr)
			}
			op.End = &t
		}
	case KindInsert:
		if req.Title == nil || strings.TrimSpace(*req.Title) == "" {
			return op, newErr(ErrBadRequest, "A new slot needs a title.")
		}
		if req.Start == "" || req.End == "" {
			return op, newErr(ErrBadRequest, "A new slot needs a start and an end.")
		}
		hint := e.agenda.Date
		if hint == "" && len(e.agenda.Slots) > 0 {
			hint = e.agenda.Slots[0].Start.In(loc).Format("2006-01-02")
		}
		st, perr := agenda.ParseLocalTime(req.Start, hint, loc)
		if perr != nil {
			return op, newErr(ErrBadRequest, "Start: %v", perr)
		}
		en, perr := agenda.ParseLocalTime(req.End, hint, loc)
		if perr != nil {
			return op, newErr(ErrBadRequest, "End: %v", perr)
		}
		ns := agenda.Slot{ID: agenda.NewID("s"), Title: strings.TrimSpace(*req.Title), Type: agenda.TypeTalk, Start: st, End: en}
		if req.Presenter != nil {
			ns.Presenter = strings.TrimSpace(*req.Presenter)
		}
		if req.Notes != nil {
			ns.Notes = strings.TrimSpace(*req.Notes)
		}
		if req.Type != nil {
			t, ok := agenda.ParseType(*req.Type)
			if !ok {
				return op, newErr(ErrBadRequest, "Unknown type %q (use talk, break, qa or other).", *req.Type)
			}
			ns.Type = t
		}
		op.NewSlot = &ns
	case KindRemove:
		s, err := slotByRef(req.Slot)
		if err != nil {
			return op, err
		}
		op.SlotID = s.ID
	case KindUpdate:
		s, err := slotByRef(req.Slot)
		if err != nil {
			return op, err
		}
		op.SlotID = s.ID
		p := agenda.SlotPatch{Title: trimPtr(req.Title), Presenter: trimPtr(req.Presenter), Notes: trimPtr(req.Notes)}
		if req.Type != nil {
			t, ok := agenda.ParseType(*req.Type)
			if !ok {
				return op, newErr(ErrBadRequest, "Unknown type %q (use talk, break, qa or other).", *req.Type)
			}
			p.Type = &t
		}
		if p.Empty() {
			return op, newErr(ErrBadRequest, "Nothing to update: give title, presenter, type or notes.")
		}
		op.Patch = &p
	case KindUndo:
		target := e.undoTargetLocked()
		if req.ChangeID != "" {
			target = e.changeLocked(req.ChangeID)
			if target == nil {
				return op, newErr(ErrNotFound, "No recent change %q.", req.ChangeID)
			}
			if target.Kind == KindUndo || target.UndoneBy != "" {
				return op, newErr(ErrConflict, "Change %s cannot be undone (already undone or itself an undo).", target.ID)
			}
		}
		if target == nil {
			return op, newErr(ErrNotFound, "There is nothing to undo.")
		}
		op.UndoOf = target.ID
	default:
		return op, newErr(ErrBadRequest, "Unknown change kind %q (use shift, set_times, insert_slot, remove_slot, update_slot or undo).", req.Kind)
	}
	return op, nil
}

func trimPtr(p *string) *string {
	if p == nil {
		return nil
	}
	s := strings.TrimSpace(*p)
	return &s
}

func conflictErr(err error) *Error {
	if c, ok := err.(agenda.Conflict); ok {
		code := ErrInvalidRange
		if c.Code == agenda.CodeNotFound {
			code = ErrNotFound
		}
		return &Error{Code: code, Message: c.Message, Details: []agenda.Conflict{c}}
	}
	return newErr(ErrBadRequest, "%v", err)
}

// computeLocked applies op to the current schedule (pure with respect to engine state).
func (e *Engine) computeLocked(op Operation) ([]agenda.Slot, []agenda.Conflict, *Error) {
	cur := e.agenda.Slots
	switch op.Kind {
	case KindShift:
		eps := append(append([]agenda.Endpoint{}, op.Endpoints...), op.AddedByFollowing...)
		return agenda.Shift(cur, eps, time.Duration(op.DeltaSeconds)*time.Second), nil, nil
	case KindSetTimes:
		out, err := agenda.SetTimes(cur, op.SlotID, op.Start, op.End)
		if err != nil {
			return nil, nil, conflictErr(err)
		}
		return out, nil, nil
	case KindInsert:
		out, _ := agenda.Insert(cur, *op.NewSlot)
		return out, nil, nil
	case KindRemove:
		out, err := agenda.Remove(cur, op.SlotID)
		if err != nil {
			return nil, nil, conflictErr(err)
		}
		return out, nil, nil
	case KindUpdate:
		out, err := agenda.Update(cur, op.SlotID, *op.Patch)
		if err != nil {
			return nil, nil, conflictErr(err)
		}
		return out, nil, nil
	case KindUndo:
		target := e.changeLocked(op.UndoOf)
		if target == nil {
			return nil, nil, newErr(ErrNotFound, "Change %s is no longer in the undo history.", op.UndoOf)
		}
		out, conflicts := agenda.Restore(cur, target.Before, target.After)
		if len(conflicts) > 0 {
			return nil, conflicts, nil
		}
		return out, nil, nil
	}
	return nil, nil, newErr(ErrBadRequest, "Unknown change kind %q.", op.Kind)
}

// assessLocked validates a proposed schedule against the live runtime.
func (e *Engine) assessLocked(after []agenda.Slot, now time.Time) ([]agenda.Conflict, []Warning) {
	loc := e.locLocked()
	conflicts := agenda.Validate(after, loc)
	var warnings []Warning
	_, changes := agenda.Diff(e.agenda.Slots, after)
	if !e.rt.Armed {
		return conflicts, warnings
	}
	for _, ch := range changes {
		if ch.Kind == "details" || ch.Kind == "added" {
			continue
		}
		if e.rt.done(ch.SlotID) {
			s, _ := e.slotLocked(ch.SlotID)
			conflicts = append(conflicts, agenda.Conflict{Code: agenda.CodeLocked, SlotIDs: []string{ch.SlotID},
				Message: fmt.Sprintf("%s has already finished; completed slots are protected during a live show.", s.Label())})
		}
	}
	sim := &evalState{slots: after, rt: e.rt.clone(), cues: e.opt.Config.Get().Cues}
	sim.evaluate(now, causeEdit)
	beforeID, afterID := "", ""
	if e.rt.Current != nil {
		beforeID = e.rt.Current.SlotID
	}
	if sim.rt.Current != nil {
		afterID = sim.rt.Current.SlotID
	}
	nameOf := func(slots []agenda.Slot, id string) string {
		i := agenda.Find(slots, id)
		if i < 0 {
			return "nothing"
		}
		return slots[i].Label()
	}
	switch {
	case beforeID != afterID:
		msg := ""
		switch {
		case beforeID == "":
			msg = fmt.Sprintf("This starts %s right now.", nameOf(after, afterID))
		case afterID == "":
			msg = fmt.Sprintf("This ends %s right now; nothing will be live until the next slot.", nameOf(e.agenda.Slots, beforeID))
		default:
			msg = fmt.Sprintf("This changes what is live right now: %s stops and %s starts.", nameOf(e.agenda.Slots, beforeID), nameOf(after, afterID))
		}
		warnings = append(warnings, Warning{Code: "active_slot_changes", Message: msg, RequiresAck: true})
	case beforeID != "":
		b, _ := e.slotLocked(beforeID)
		ai := agenda.Find(after, beforeID)
		if ai >= 0 && !after[ai].End.Equal(b.End) {
			warnings = append(warnings, Warning{Code: "current_deadline_changes",
				Message: fmt.Sprintf("The live countdown changes: %s now ends %s (was %s, %s).", b.Label(), agenda.Clock(after[ai].End, loc), agenda.Clock(b.End, loc), agenda.FormatDelta(after[ai].End.Sub(b.End)))})
		}
	}
	if orderOf(e.agenda.Slots) != orderOf(after) {
		warnings = append(warnings, Warning{Code: "reorders_slots", Message: "This changes the order of slots."})
	}
	return conflicts, warnings
}

func orderOf(slots []agenda.Slot) string {
	ids := make([]string, len(slots))
	for i, s := range slots {
		ids[i] = s.ID
	}
	return strings.Join(ids, ",")
}

func (e *Engine) previewLocked(a Actor, req ChangeRequest, r clock.Reading) (*Preview, *Error) {
	op, err := e.buildOperationLocked(req)
	if err != nil {
		return nil, err
	}
	after, conflicts, cerr := e.computeLocked(op)
	if cerr != nil {
		return nil, cerr
	}
	p := &Preview{ExpectedRevision: e.revision, Operation: op, Conflicts: []agenda.Conflict{}, Warnings: []Warning{}, EndpointChanges: []EndpointView{}, SlotChanges: []agenda.SlotChange{}}
	loc := e.locLocked()
	if after != nil {
		vc, warnings := e.assessLocked(after, r.Agenda)
		conflicts = append(conflicts, vc...)
		p.Warnings = append(p.Warnings, warnings...)
		eps, changes := agenda.Diff(e.agenda.Slots, after)
		for _, ep := range eps {
			s, _ := e.slotLocked(ep.SlotID)
			p.EndpointChanges = append(p.EndpointChanges, EndpointView{SlotID: ep.SlotID, Title: s.Title, Edge: ep.Edge, From: ep.From, To: ep.To,
				FromLocal: agenda.Clock(ep.From, loc), ToLocal: agenda.Clock(ep.To, loc)})
		}
		p.SlotChanges = append(p.SlotChanges, changes...)
		p.Readback = readback(e.agenda.Slots, after, changes, loc)
		if len(changes) == 0 && len(conflicts) == 0 {
			conflicts = append(conflicts, agenda.Conflict{Code: "no_change", Message: "This change would not alter the schedule."})
		}
	}
	p.Conflicts = append(p.Conflicts, conflicts...)
	p.Summary = e.summaryLocked(op, loc)
	p.Valid = len(p.Conflicts) == 0
	if p.Valid {
		exp := r.Wall.Add(previewTTL)
		p.Token = agenda.NewID("pv")
		p.ExpiresAt = &exp
		if len(e.previews) >= maxPreviews {
			e.prunePreviewsLocked(r.Wall.Add(previewTTL)) // drop everything older than a fresh one
		}
		e.previews[p.Token] = &storedPreview{p: p, op: op, revision: e.revision, expires: exp, actor: a}
	}
	return p, nil
}

func (e *Engine) prunePreviewsLocked(now time.Time) {
	for k, v := range e.previews {
		if !now.Before(v.expires) {
			delete(e.previews, k)
		}
	}
	for k, v := range e.imports {
		if !now.Before(v.expires) {
			delete(e.imports, k)
		}
	}
}

func missingAcks(ws []Warning, acks []string) []Warning {
	have := map[string]bool{}
	for _, a := range acks {
		have[a] = true
	}
	var out []Warning
	for _, w := range ws {
		if w.RequiresAck && !have[w.Code] {
			out = append(out, w)
		}
	}
	return out
}

// applyOpLocked recomputes op against the current state and commits it.
func (e *Engine) applyOpLocked(a Actor, op Operation, acks []string, reqID string, r clock.Reading) (*CommitResult, *Snapshot, []CueEvent, *Error) {
	after, conflicts, cerr := e.computeLocked(op)
	if cerr != nil {
		return nil, nil, nil, cerr
	}
	if len(conflicts) == 0 {
		var ws []Warning
		conflicts, ws = e.assessLocked(after, r.Agenda)
		if len(conflicts) == 0 {
			if miss := missingAcks(ws, acks); len(miss) > 0 {
				err := newErr(ErrAckRequired, "%s Confirm to continue.", miss[0].Message)
				err.Details = map[string]any{"warnings": miss}
				return nil, nil, nil, err
			}
		}
	}
	if len(conflicts) > 0 {
		err := newErr(ErrInvalidRange, "%s Nothing was changed.", conflicts[0].Message)
		err.Details = map[string]any{"conflicts": conflicts}
		return nil, nil, nil, err
	}
	loc := e.locLocked()
	before := e.agenda.Slots
	_, changes := agenda.Diff(before, after)
	if len(changes) == 0 {
		return nil, nil, nil, newErr(ErrInvalidRange, "This change would not alter the schedule. Nothing was changed.")
	}
	summary := e.summaryLocked(op, loc)
	rec := &ChangeRecord{ID: fmt.Sprintf("c%d", e.revision+1), Revision: e.revision + 1, At: r.Agenda, Actor: a, Kind: op.Kind, Summary: summary,
		Before: map[string]*agenda.Slot{}, After: map[string]*agenda.Slot{}}
	var ids []string
	for _, ch := range changes {
		ids = append(ids, ch.SlotID)
		rec.Before[ch.SlotID] = slotPtr(before, ch.SlotID)
		rec.After[ch.SlotID] = slotPtr(after, ch.SlotID)
	}
	if op.Kind == KindUndo {
		rec.Undoes = op.UndoOf
		if t := e.changeLocked(op.UndoOf); t != nil {
			t.UndoneBy = rec.ID
		}
	}
	rb := readback(before, after, changes, loc)
	e.agenda.Slots = after
	e.revision++
	e.changes = append(e.changes, rec)
	if len(e.changes) > maxChanges {
		e.changes = e.changes[len(e.changes)-maxChanges:]
	}
	// Outstanding previews now carry an old revision and are rejected as stale.
	snap, cues := e.commitLocked(r, causeEdit)
	e.auditLocked(a, "change:"+op.Kind, reqID, ids, summary, r.Agenda)
	res := &CommitResult{Status: "committed", ChangeID: rec.ID, Revision: e.revision, Summary: summary, Readback: rb, Runtime: snap.Runtime, Change: summarize(rec)}
	return res, snap, cues, nil
}

func slotPtr(slots []agenda.Slot, id string) *agenda.Slot {
	i := agenda.Find(slots, id)
	if i < 0 {
		return nil
	}
	c := agenda.CloneSlots(slots[i : i+1])[0]
	return &c
}

func (e *Engine) changeLocked(id string) *ChangeRecord {
	for _, c := range e.changes {
		if c.ID == id {
			return c
		}
	}
	return nil
}

// undoTargetLocked returns the most recent change that is not an undo and has not been undone.
func (e *Engine) undoTargetLocked() *ChangeRecord {
	for i := len(e.changes) - 1; i >= 0; i-- {
		c := e.changes[i]
		if c.Kind == KindReplace {
			return nil // never undo across an import
		}
		if c.Kind == KindUndo || c.UndoneBy != "" {
			continue
		}
		return c
	}
	return nil
}

func (e *Engine) summaryLocked(op Operation, loc *time.Location) string {
	name := func(id string) string {
		if s, ok := e.slotLocked(id); ok {
			return fmt.Sprintf("%q", s.Title)
		}
		return id
	}
	switch op.Kind {
	case KindShift:
		eps := append(append([]agenda.Endpoint{}, op.Endpoints...), op.AddedByFollowing...)
		slots := map[string]bool{}
		for _, ep := range eps {
			slots[ep.SlotID] = true
		}
		return fmt.Sprintf("Shift %s · %d endpoint(s) across %d slot(s)", agenda.FormatDelta(time.Duration(op.DeltaSeconds)*time.Second), len(eps), len(slots))
	case KindSetTimes:
		s, _ := e.slotLocked(op.SlotID)
		st, en := s.Start, s.End
		if op.Start != nil {
			st = *op.Start
		}
		if op.End != nil {
			en = *op.End
		}
		return fmt.Sprintf("Set %s to %s–%s", name(op.SlotID), agenda.Clock(st, loc), agenda.Clock(en, loc))
	case KindInsert:
		return fmt.Sprintf("Add %q %s", op.NewSlot.Title, agenda.Span(*op.NewSlot, loc))
	case KindRemove:
		return "Remove " + name(op.SlotID)
	case KindUpdate:
		return "Edit details of " + name(op.SlotID)
	case KindUndo:
		if t := e.changeLocked(op.UndoOf); t != nil {
			return "Undo: " + t.Summary
		}
		return "Undo " + op.UndoOf
	}
	return op.Kind
}

// readback renders a change in plain language for voice confirmation and the UI.
func readback(before, after []agenda.Slot, changes []agenda.SlotChange, loc *time.Location) string {
	if len(changes) == 0 {
		return "Nothing changes."
	}
	bmap, amap := map[string]agenda.Slot{}, map[string]agenda.Slot{}
	for _, s := range before {
		bmap[s.ID] = s
	}
	for _, s := range after {
		amap[s.ID] = s
	}
	count := map[string]int{}
	for _, ch := range changes {
		s, ok := amap[ch.SlotID]
		if !ok {
			s = bmap[ch.SlotID]
		}
		count[displayName(s)]++
	}
	nameOf := func(s agenda.Slot) string {
		n := displayName(s)
		if count[n] > 1 && n != s.Title {
			return fmt.Sprintf("%s (%s)", n, s.Title)
		}
		return n
	}
	type group struct {
		delta time.Duration
		names []string
	}
	var groups []*group
	var parts []string
	// Present changes in schedule order of the resulting agenda.
	order := map[string]int{}
	for i, s := range after {
		order[s.ID] = i
	}
	sorted := append([]agenda.SlotChange(nil), changes...)
	sort.SliceStable(sorted, func(i, j int) bool { return order[sorted[i].SlotID] < order[sorted[j].SlotID] })
	for _, ch := range sorted {
		a, b := amap[ch.SlotID], bmap[ch.SlotID]
		switch ch.Kind {
		case "moved":
			d := a.Start.Sub(b.Start)
			var g *group
			for _, x := range groups {
				if x.delta == d {
					g = x
				}
			}
			if g == nil {
				g = &group{delta: d}
				groups = append(groups, g)
			}
			g.names = append(g.names, nameOf(a))
		case "resized":
			n := nameOf(a)
			switch {
			case !a.Start.Equal(b.Start) && a.End.Equal(b.End):
				parts = append(parts, fmt.Sprintf("%s starts %s and still ends %s", n, agenda.Clock(a.Start, loc), agenda.Clock(a.End, loc)))
			case a.Start.Equal(b.Start) && !a.End.Equal(b.End):
				parts = append(parts, fmt.Sprintf("%s still starts %s and now ends %s", n, agenda.Clock(a.Start, loc), agenda.Clock(a.End, loc)))
			default:
				parts = append(parts, fmt.Sprintf("%s now runs %s (was %s)", n, agenda.Span(a, loc), agenda.Span(b, loc)))
			}
		case "added":
			parts = append(parts, fmt.Sprintf("adds %q at %s", a.Title, agenda.Span(a, loc)))
		case "removed":
			parts = append(parts, fmt.Sprintf("removes %q (%s)", b.Title, agenda.Span(b, loc)))
		case "details":
			if a.Title != b.Title {
				parts = append(parts, fmt.Sprintf("renames %q to %q", b.Title, a.Title))
			} else {
				parts = append(parts, fmt.Sprintf("updates the details of %s", nameOf(a)))
			}
		}
	}
	var lead []string
	for _, g := range groups {
		dir := "later"
		d := g.delta
		if d < 0 {
			dir, d = "earlier", -d
		}
		verb := "moves"
		if len(g.names) > 1 {
			verb = "move"
		}
		lead = append(lead, fmt.Sprintf("%s %s %s %s", joinNames(g.names), verb, spokenDuration(d), dir))
	}
	all := append(lead, parts...)
	text := strings.Join(all, "; ")
	if text != "" {
		text = strings.ToUpper(text[:1]) + text[1:]
	}
	return text + ". Nothing else changes."
}

func joinNames(n []string) string {
	switch len(n) {
	case 0:
		return ""
	case 1:
		return n[0]
	case 2:
		return n[0] + " and " + n[1]
	}
	return strings.Join(n[:len(n)-1], ", ") + " and " + n[len(n)-1]
}

func spokenDuration(d time.Duration) string {
	m := int64(d / time.Minute)
	s := int64((d % time.Minute) / time.Second)
	plural := func(n int64, unit string) string {
		if n == 1 {
			return "1 " + unit
		}
		return fmt.Sprintf("%d %ss", n, unit)
	}
	switch {
	case m == 0:
		return plural(s, "second")
	case s == 0:
		return plural(m, "minute")
	}
	return plural(m, "minute") + " " + plural(s, "second")
}
