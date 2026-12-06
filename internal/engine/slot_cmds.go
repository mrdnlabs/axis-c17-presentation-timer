package engine

import (
	"encoding/json"
	"fmt"

	"c17timer/internal/clock"
)

// SlotWriteOptions control the dedicated slot tools. Without Apply they only
// preview. With Apply they preview and commit atomically, but only when
// ExpectedRevision matches the current schedule (the caller has seen it).
type SlotWriteOptions struct {
	Apply            bool     `json:"apply,omitempty"`
	ExpectedRevision *int64   `json:"expected_revision,omitempty"`
	RequestID        string   `json:"request_id,omitempty"`
	Acknowledge      []string `json:"acknowledge,omitempty"`
}

// CreateSlotRequest is the input of create_slot.
type CreateSlotRequest struct {
	Title     string  `json:"title"`
	Start     string  `json:"start"`
	End       string  `json:"end"`
	Presenter *string `json:"presenter,omitempty"`
	Type      *string `json:"type,omitempty"`
	Notes     *string `json:"notes,omitempty"`
	SlotWriteOptions
}

// DeleteSlotRequest is the input of delete_slot.
type DeleteSlotRequest struct {
	Slot string `json:"slot"`
	SlotWriteOptions
}

// UpdateSlotRequest is the input of update_slot (details only).
type UpdateSlotRequest struct {
	Slot      string  `json:"slot"`
	Title     *string `json:"title,omitempty"`
	Presenter *string `json:"presenter,omitempty"`
	Type      *string `json:"type,omitempty"`
	Notes     *string `json:"notes,omitempty"`
	SlotWriteOptions
}

// SetSlotTimesRequest is the input of set_slot_times.
type SetSlotTimesRequest struct {
	Slot  string `json:"slot"`
	Start string `json:"start,omitempty"`
	End   string `json:"end,omitempty"`
	SlotWriteOptions
}

// SlotWriteResult reports either a preview or a committed change.
type SlotWriteResult struct {
	Mode     string        `json:"mode"` // "preview" or "applied"
	Preview  *Preview      `json:"preview"`
	Commit   *CommitResult `json:"commit,omitempty"`
	NextStep string        `json:"next_step,omitempty"`
}

// ChangeNow previews req and, when opt.Apply is set, commits it in the same
// critical section (no other change can slip in between).
func (e *Engine) ChangeNow(a Actor, req ChangeRequest, opt SlotWriteOptions) (*SlotWriteResult, *Error) {
	if !opt.Apply {
		p, err := e.PreviewChange(a, req)
		if err != nil {
			return nil, err
		}
		out := &SlotWriteResult{Mode: "preview", Preview: p}
		if p.Valid {
			out.NextStep = fmt.Sprintf("Read the change back to the user. To commit, call apply_change with preview_token %q, or repeat this call with apply=true and expected_revision=%d.", p.Token, p.ExpectedRevision)
		} else {
			out.NextStep = "Not valid: explain the conflicts; nothing was changed."
		}
		return out, nil
	}
	if a.Role < RoleOperator {
		return nil, newErr(ErrForbidden, "Applying changes requires the operator role.")
	}
	if opt.ExpectedRevision == nil {
		return nil, newErr(ErrBadRequest, "apply=true needs expected_revision (from list_schedule, get_runtime or a preview) so a change made by someone else is never overwritten.")
	}
	var out *SlotWriteResult
	var err *Error
	e.do(func(r clock.Reading) (*Snapshot, []CueEvent) {
		if *opt.ExpectedRevision != e.revision {
			err = e.staleErrLocked()
			return nil, nil
		}
		p, perr := e.previewLocked(a, req, r)
		if perr != nil {
			err = perr
			return nil, nil
		}
		delete(e.previews, p.Token)
		if !p.Valid {
			err = newErr(ErrInvalidRange, "%s Nothing was changed.", p.Conflicts[0].Message)
			err.Details = map[string]any{"conflicts": p.Conflicts}
			return nil, nil
		}
		res, snap, cues, aerr := e.applyOpLocked(a, p.Operation, opt.Acknowledge, opt.RequestID, r)
		if aerr != nil {
			err = aerr
			return nil, nil
		}
		p.Token, p.ExpiresAt = "", nil
		out = &SlotWriteResult{Mode: "applied", Preview: p, Commit: res}
		return snap, cues
	})
	return out, err
}

func appliesIf(raw json.RawMessage) bool {
	var probe struct {
		Apply bool `json:"apply"`
	}
	_ = json.Unmarshal(raw, &probe)
	return probe.Apply
}

func (e *Engine) registerSlotCRUD(changeProps map[string]any) {
	writeProps := func(extra map[string]any) map[string]any {
		p := map[string]any{
			"apply":             boolean("false (default): only preview and return the diff. true: commit now (needs expected_revision)."),
			"expected_revision": propRevision,
			"request_id":        propRequestID,
			"acknowledge":       propAck,
		}
		for k, v := range extra {
			p[k] = v
		}
		return p
	}
	e.Register(Command{Name: "create_slot", MinRole: RoleOperator, MutatesIf: appliesIf, Voice: true,
		Description: "Create a new scheduled item. Previews by default (exact diff, conflicts, read-back); commits with apply=true and expected_revision. Overlaps are rejected, never rippled.",
		Schema: obj(writeProps(map[string]any{
			"title": str("Title shown on the agenda."), "start": changeProps["start"], "end": changeProps["end"],
			"presenter": changeProps["presenter"], "type": changeProps["type"], "notes": changeProps["notes"],
		}), "title", "start", "end"),
		Run: func(a Actor, raw json.RawMessage) (any, *Error) {
			req, err := Decode[CreateSlotRequest](raw)
			if err != nil {
				return nil, err
			}
			title := req.Title
			return e.ChangeNow(a, ChangeRequest{Kind: KindInsert, Title: &title, Start: req.Start, End: req.End, Presenter: req.Presenter, Type: req.Type, Notes: req.Notes}, req.SlotWriteOptions)
		}})
	e.Register(Command{Name: "delete_slot", MinRole: RoleOperator, MutatesIf: appliesIf, Voice: true,
		Description: "Delete a scheduled item. Previews by default; commits with apply=true and expected_revision. Deleting the live slot needs acknowledge [\"active_slot_changes\"]; finished slots are protected during a live show.",
		Schema:      obj(writeProps(map[string]any{"slot": str("Slot id or exact title/presenter.")}), "slot"),
		Run: func(a Actor, raw json.RawMessage) (any, *Error) {
			req, err := Decode[DeleteSlotRequest](raw)
			if err != nil {
				return nil, err
			}
			return e.ChangeNow(a, ChangeRequest{Kind: KindRemove, Slot: req.Slot}, req.SlotWriteOptions)
		}})
	e.Register(Command{Name: "update_slot", MinRole: RoleOperator, MutatesIf: appliesIf,
		Description: "Change a scheduled item's title, presenter, type or private notes (times: use set_slot_times or preview_change). Previews by default; commits with apply=true and expected_revision.",
		Schema: obj(writeProps(map[string]any{
			"slot": str("Slot id or exact title/presenter."), "title": changeProps["title"], "presenter": changeProps["presenter"],
			"type": changeProps["type"], "notes": changeProps["notes"],
		}), "slot"),
		Run: func(a Actor, raw json.RawMessage) (any, *Error) {
			req, err := Decode[UpdateSlotRequest](raw)
			if err != nil {
				return nil, err
			}
			return e.ChangeNow(a, ChangeRequest{Kind: KindUpdate, Slot: req.Slot, Title: req.Title, Presenter: req.Presenter, Type: req.Type, Notes: req.Notes}, req.SlotWriteOptions)
		}})
	e.Register(Command{Name: "set_slot_times", MinRole: RoleOperator, MutatesIf: appliesIf, Voice: true,
		Description: "Set one scheduled item's start and/or end (local HH:MM). Nothing else moves; collisions are reported. Previews by default; commits with apply=true and expected_revision.",
		Schema:      obj(writeProps(map[string]any{"slot": str("Slot id or exact title/presenter."), "start": changeProps["start"], "end": changeProps["end"]}), "slot"),
		Run: func(a Actor, raw json.RawMessage) (any, *Error) {
			req, err := Decode[SetSlotTimesRequest](raw)
			if err != nil {
				return nil, err
			}
			return e.ChangeNow(a, ChangeRequest{Kind: KindSetTimes, Slot: req.Slot, Start: req.Start, End: req.End}, req.SlotWriteOptions)
		}})
}
