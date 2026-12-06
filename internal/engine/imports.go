package engine

import (
	"fmt"
	"time"

	"c17timer/internal/agenda"
	"c17timer/internal/clock"
	"c17timer/internal/csvimport"
)

// ImportRequest is the input of validate_import.
type ImportRequest struct {
	CSV      string `json:"csv"`
	TimeZone string `json:"time_zone"`
	Date     string `json:"date,omitempty"`
	Label    string `json:"label,omitempty"`
	Filename string `json:"filename,omitempty"`
}

// ImportPreview is the validation report plus a token when the file is valid.
type ImportPreview struct {
	*csvimport.Report
	Token        string     `json:"import_token,omitempty"`
	ExpiresAt    *time.Time `json:"expires_at,omitempty"`
	ReplacesLive bool       `json:"replaces_live"`
}

// ApplyImportRequest is the input of apply_import.
type ApplyImportRequest struct {
	ImportToken string `json:"import_token"`
	ReplaceLive bool   `json:"replace_live,omitempty"`
	RequestID   string `json:"request_id,omitempty"`
}

type storedImport struct {
	ag      *agenda.Agenda
	expires time.Time
}

const importTTL = 10 * time.Minute

// ValidateImport parses a CSV without touching the running show.
func (e *Engine) ValidateImport(a Actor, req ImportRequest) (*ImportPreview, *Error) {
	if len(req.CSV) > csvimport.MaxBytes {
		return nil, newErr(ErrBadRequest, "The file is larger than %d KB.", csvimport.MaxBytes/1024)
	}
	rep := csvimport.Parse([]byte(req.CSV), csvimport.Options{TimeZone: req.TimeZone, Date: req.Date, Label: req.Label, Source: req.Filename})
	out := &ImportPreview{Report: rep}
	e.do(func(r clock.Reading) (*Snapshot, []CueEvent) {
		out.ReplacesLive = e.rt.Armed
		if rep.Valid {
			exp := r.Wall.Add(importTTL)
			out.Token, out.ExpiresAt = agenda.NewID("im"), &exp
			e.imports[out.Token] = &storedImport{ag: rep.Agenda, expires: exp}
		}
		return nil, nil
	})
	return out, nil
}

// ApplyImport replaces the schedule with a validated import. Replacing the
// schedule of an armed show is a separate explicit action reserved for admins.
func (e *Engine) ApplyImport(a Actor, req ApplyImportRequest) (res *CommitResult, err *Error) {
	e.do(func(r clock.Reading) (*Snapshot, []CueEvent) {
		si := e.imports[req.ImportToken]
		if si == nil {
			err = newErr(ErrExpiredPreview, "That import preview expired or is unknown. Validate the file again.")
			return nil, nil
		}
		if e.rt.Armed {
			if !req.ReplaceLive {
				err = newErr(ErrConflict, "The show is armed. Disarm first, or confirm replacing the live schedule (replace_live).")
				return nil, nil
			}
			if a.Role < RoleAdmin {
				err = newErr(ErrForbidden, "Replacing the schedule of a running show requires the admin role.")
				return nil, nil
			}
		}
		delete(e.imports, req.ImportToken)
		ag := si.ag.Clone()
		msg := fmt.Sprintf("Imported %q: %d slots, %s, time zone %s.", ag.Label, len(ag.Slots), ag.Date, ag.TimeZone)
		e.replaceAgendaLocked(a, ag, r.Agenda, msg)
		if e.rt.Armed {
			e.noticeLocked(r.Agenda, "schedule_replaced", "warning", "The live schedule was replaced by an import; show history was reset.")
		}
		snap, cues := e.commitLocked(r, causeCommand)
		e.auditLocked(a, "apply_import", req.RequestID, nil, msg, r.Agenda)
		res = &CommitResult{Status: "committed", Revision: e.revision, Summary: msg, Readback: msg, Runtime: snap.Runtime}
		return snap, cues
	})
	return res, err
}

// PreviewChange computes a change without applying it.
func (e *Engine) PreviewChange(a Actor, req ChangeRequest) (p *Preview, err *Error) {
	e.do(func(r clock.Reading) (*Snapshot, []CueEvent) {
		p, err = e.previewLocked(a, req, r)
		return nil, nil
	})
	return p, err
}

// ApplyChange commits a previewed change if the schedule has not changed since.
func (e *Engine) ApplyChange(a Actor, req ApplyRequest) (res *CommitResult, err *Error) {
	e.do(func(r clock.Reading) (*Snapshot, []CueEvent) {
		sp := e.previews[req.PreviewToken]
		switch {
		case req.PreviewToken == "":
			err = newErr(ErrBadRequest, "preview_token is required; call preview_change first.")
		case sp == nil || !r.Wall.Before(sp.expires):
			err = newErr(ErrExpiredPreview, "That preview expired. Preview the change again.")
		case sp.revision != e.revision || (req.ExpectedRevision != nil && *req.ExpectedRevision != e.revision):
			err = e.staleErrLocked()
		}
		if err != nil {
			return nil, nil
		}
		var snap *Snapshot
		var cues []CueEvent
		res, snap, cues, err = e.applyOpLocked(a, sp.op, req.Acknowledge, req.RequestID, r)
		if err == nil {
			delete(e.previews, req.PreviewToken)
		}
		return snap, cues
	})
	return res, err
}

func (e *Engine) staleErrLocked() *Error {
	err := newErr(ErrStalePreview, "The schedule changed after this preview (now revision %d). Nothing was applied; preview again.", e.revision)
	details := map[string]any{"current_revision": e.revision}
	if len(e.changes) > 0 {
		last := summarize(e.changes[len(e.changes)-1])
		details["last_change"] = last
		err.Message = fmt.Sprintf("The schedule was changed by %s (%s) after this preview. Nothing was applied; preview again.", last.Actor, last.Summary)
	}
	err.Details = details
	return err
}

// UndoChange reverts the most recent (or the named) change as a new revision.
func (e *Engine) UndoChange(a Actor, req UndoRequest) (res *CommitResult, err *Error) {
	e.do(func(r clock.Reading) (*Snapshot, []CueEvent) {
		if e.agenda == nil {
			err = newErr(ErrConflict, "No agenda is loaded.")
			return nil, nil
		}
		if req.ExpectedRevision != nil && *req.ExpectedRevision != e.revision {
			err = e.staleErrLocked()
			return nil, nil
		}
		op, berr := e.buildOperationLocked(ChangeRequest{Kind: KindUndo, ChangeID: req.ChangeID})
		if berr != nil {
			err = berr
			return nil, nil
		}
		var snap *Snapshot
		var cues []CueEvent
		res, snap, cues, err = e.applyOpLocked(a, op, req.Acknowledge, req.RequestID, r)
		return snap, cues
	})
	return res, err
}
