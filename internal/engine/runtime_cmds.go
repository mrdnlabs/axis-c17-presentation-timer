package engine

import (
	"fmt"
	"strings"
	"time"

	"c17timer/internal/agenda"
	"c17timer/internal/clock"
)

// RuntimeResult is returned by live-control commands.
type RuntimeResult struct {
	Status  string      `json:"status"`
	Message string      `json:"message"`
	Runtime RuntimeView `json:"runtime"`
}

// HoldRequest is the input of set_hold.
type HoldRequest struct {
	Held      *bool  `json:"held"`
	RequestID string `json:"request_id,omitempty"`
}

// AdvanceRequest is the input of advance (Next).
type AdvanceRequest struct {
	ExpectedCurrentSlotID *string  `json:"expected_current_slot_id,omitempty"`
	ToSlot                string   `json:"to_slot,omitempty"`
	RequestID             string   `json:"request_id,omitempty"`
	Acknowledge           []string `json:"acknowledge,omitempty"`
}

// MuteRequest is the input of set_muted.
type MuteRequest struct {
	Muted     *bool  `json:"muted"`
	RequestID string `json:"request_id,omitempty"`
}

// ArmRequest is the input of set_armed.
type ArmRequest struct {
	Armed       *bool    `json:"armed"`
	ClientTime  string   `json:"client_time,omitempty"`
	Acknowledge []string `json:"acknowledge,omitempty"`
	RequestID   string   `json:"request_id,omitempty"`
}

// RehearsalRequest is the input of set_rehearsal_clock. AgendaTime is the agenda
// time "now" should become (ISO 8601, or HH:MM on the agenda date); empty clears it.
type RehearsalRequest struct {
	AgendaTime string `json:"agenda_time,omitempty"`
	RequestID  string `json:"request_id,omitempty"`
}

// DemoRequest is the input of load_demo_agenda.
type DemoRequest struct {
	StartInMinutes *int   `json:"start_in_minutes,omitempty"`
	TimeZone       string `json:"time_zone,omitempty"`
	RequestID      string `json:"request_id,omitempty"`
}

// ResetRequest is the input of reset_runtime.
type ResetRequest struct {
	RequestID string `json:"request_id,omitempty"`
}

func (e *Engine) requireArmedLocked() *Error {
	if e.agenda == nil {
		return newErr(ErrConflict, "No agenda is loaded.")
	}
	if !e.rt.Armed {
		return newErr(ErrConflict, "The show is disarmed. Arm it first; while disarmed nothing drives the presenter display.")
	}
	return nil
}

// SetHold holds or releases the current slot (or the idle gap).
func (e *Engine) SetHold(a Actor, req HoldRequest) (res *RuntimeResult, err *Error) {
	if req.Held == nil {
		return nil, newErr(ErrBadRequest, "held (true or false) is required.")
	}
	e.do(func(r clock.Reading) (*Snapshot, []CueEvent) {
		if err = e.requireArmedLocked(); err != nil {
			return nil, nil
		}
		loc := e.locLocked()
		status, msg := "unchanged", ""
		if *req.Held {
			target := ""
			if e.rt.Current != nil {
				target = e.rt.Current.SlotID
			}
			if e.rt.Hold != nil && e.rt.Hold.SlotID == target && !e.rt.Hold.Auto {
				msg = "Already on hold."
			} else {
				e.rt.Hold = &Hold{SlotID: target, Since: r.Agenda}
				status = "held"
				if s, ok := e.slotLocked(target); ok {
					msg = fmt.Sprintf("Hold on: %s will not hand off at %s; the countdown keeps running and then shows TIME.", s.Label(), agenda.Clock(s.End, loc))
				} else {
					msg = "Hold on: the next slot will not start automatically."
				}
			}
		} else if e.rt.Hold == nil {
			msg = "No hold was active."
		} else {
			e.rt.Hold = nil
			status, msg = "released", "Hold released; the show follows the schedule again."
		}
		snap, cues := e.commitLocked(r, causeCommand)
		if status == "released" && e.rt.Current != nil {
			if s, ok := e.slotLocked(e.rt.Current.SlotID); ok {
				msg += " Live now: " + s.Label() + "."
			}
		}
		if status != "unchanged" {
			e.auditLocked(a, "set_hold", req.RequestID, nil, msg, r.Agenda)
		}
		res = &RuntimeResult{Status: status, Message: msg, Runtime: snap.Runtime}
		return snap, cues
	})
	return res, err
}

// Advance implements Next.
func (e *Engine) Advance(a Actor, req AdvanceRequest) (res *RuntimeResult, err *Error) {
	e.do(func(r clock.Reading) (*Snapshot, []CueEvent) {
		if err = e.requireArmedLocked(); err != nil {
			return nil, nil
		}
		curID := ""
		if e.rt.Current != nil {
			curID = e.rt.Current.SlotID
		}
		if req.ExpectedCurrentSlotID != nil && *req.ExpectedCurrentSlotID != curID {
			live := "nothing"
			if s, ok := e.slotLocked(curID); ok {
				live = s.Label()
			}
			err = &Error{Code: ErrConflict, Message: fmt.Sprintf("The live slot changed before Next was applied (live now: %s). Nothing was changed.", live),
				Details: map[string]any{"current_slot_id": curID}}
			return nil, nil
		}
		loc := e.locLocked()
		st := e.stateLocked()
		var target agenda.Slot
		if req.ToSlot != "" {
			id, rerr := e.resolveLocked(req.ToSlot)
			if rerr != nil {
				err = rerr
				return nil, nil
			}
			target, _ = e.slotLocked(id)
			if id == curID || e.rt.done(id) {
				err = newErr(ErrConflict, "%s is live or already finished; choose an upcoming slot.", target.Label())
				return nil, nil
			}
		} else if t, ok := st.nextTarget(); ok {
			target = t
		} else if e.rt.Current == nil {
			err = newErr(ErrConflict, "Nothing is left to start.")
			return nil, nil
		} else {
			cur, _ := e.slotLocked(curID)
			st.finish(r.Agenda, "next", StatusAdvanced)
			msg := fmt.Sprintf("%s ended; nothing else is scheduled.", cur.Label())
			snap, cues := e.commitLocked(r, causeCommand)
			e.auditLocked(a, "advance", req.RequestID, []string{curID}, msg, r.Agenda)
			res = &RuntimeResult{Status: "advanced", Message: msg, Runtime: snap.Runtime}
			return snap, cues
		}
		// Explicitly skipping slots needs confirmation.
		sim := &evalState{slots: st.slots, rt: e.rt.clone(), cues: st.cues}
		if skips, _ := sim.advance(r.Agenda, target); len(skips) > 0 && !contains(req.Acknowledge, "skips_slots") {
			var names []string
			for _, id := range skips {
				if s, ok := e.slotLocked(id); ok {
					names = append(names, s.Label())
				}
			}
			err = newErr(ErrAckRequired, "Next to %s skips %s. Confirm to continue.", target.Label(), strings.Join(names, ", "))
			err.Details = map[string]any{"warnings": []Warning{{Code: "skips_slots", Message: err.Message, RequiresAck: true}}}
			return nil, nil
		}
		skipped, overdue := st.advance(r.Agenda, target)
		msg := fmt.Sprintf("Live now: %s until %s.", target.Label(), agenda.Clock(target.End, loc))
		if gained := target.Start.Sub(r.Agenda); gained >= time.Minute {
			msg += fmt.Sprintf(" It started %s early, so it has that much more time.", strings.TrimPrefix(agenda.FormatDelta(gained), "+"))
		}
		if overdue {
			msg = fmt.Sprintf("Live now: %s, but its scheduled end (%s) has passed, so it is held and shows TIME. Adjust its end or press Next again.", target.Label(), agenda.Clock(target.End, loc))
			e.noticeLocked(r.Agenda, "overdue_activation", "warning", msg)
		}
		if len(skipped) > 0 {
			msg += fmt.Sprintf(" Skipped %d slot(s).", len(skipped))
		}
		snap, cues := e.commitLocked(r, causeCommand)
		e.auditLocked(a, "advance", req.RequestID, append([]string{curID, target.ID}, skipped...), msg, r.Agenda)
		res = &RuntimeResult{Status: "advanced", Message: msg, Runtime: snap.Runtime}
		return snap, cues
	})
	return res, err
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// SetMuted mutes or unmutes cue audio globally (works armed or disarmed).
func (e *Engine) SetMuted(a Actor, req MuteRequest) (res *RuntimeResult, err *Error) {
	if req.Muted == nil {
		return nil, newErr(ErrBadRequest, "muted (true or false) is required.")
	}
	e.do(func(r clock.Reading) (*Snapshot, []CueEvent) {
		status := "unchanged"
		if e.rt.Muted != *req.Muted {
			e.rt.Muted = *req.Muted
			status = map[bool]string{true: "muted", false: "unmuted"}[e.rt.Muted]
		}
		msg := "Cue audio is on."
		if e.rt.Muted {
			msg = "Cue audio is muted (display and light cues continue)."
		}
		snap, cues := e.commitLocked(r, causeCommand)
		if status != "unchanged" {
			e.auditLocked(a, "set_muted", req.RequestID, nil, msg, r.Agenda)
		}
		res = &RuntimeResult{Status: status, Message: msg, Runtime: snap.Runtime}
		return snap, cues
	})
	return res, err
}

// SetArmed arms or disarms the show.
func (e *Engine) SetArmed(a Actor, req ArmRequest) (res *RuntimeResult, err *Error) {
	if req.Armed == nil {
		return nil, newErr(ErrBadRequest, "armed (true or false) is required.")
	}
	var preflight []Warning
	if *req.Armed && e.opt.Preflight != nil {
		preflight = e.opt.Preflight()
	}
	e.do(func(r clock.Reading) (*Snapshot, []CueEvent) {
		if !*req.Armed {
			status, msg := "unchanged", "Already disarmed."
			if e.rt.Armed {
				e.rt.Armed, e.rt.DisarmReason = false, "manual"
				status, msg = "disarmed", "Disarmed: the presenter display, light and audio are released. Runtime history is kept."
			}
			snap, _ := e.commitLocked(r, causeCommand)
			if status != "unchanged" {
				e.auditLocked(a, "set_armed", req.RequestID, nil, msg, r.Agenda)
			}
			res = &RuntimeResult{Status: status, Message: msg, Runtime: snap.Runtime}
			return snap, nil
		}
		if e.agenda == nil {
			err = newErr(ErrConflict, "Import an agenda before arming the show.")
			return nil, nil
		}
		if e.rt.Armed {
			snap := e.snapshotLocked(r)
			res = &RuntimeResult{Status: "unchanged", Message: "Already armed.", Runtime: snap.Runtime}
			return snap, nil
		}
		warns := append([]Warning(nil), preflight...)
		if !e.opt.Clock.Valid() {
			warns = append(warns, Warning{Code: "clock_invalid", RequiresAck: true,
				Message: fmt.Sprintf("The device clock reads %s, which looks wrong. Fix time sync (NTP) before arming.", r.Wall.UTC().Format(time.RFC3339))})
		}
		if req.ClientTime != "" {
			if ct, perr := time.Parse(time.RFC3339, req.ClientTime); perr == nil {
				if skew := r.Wall.Sub(ct); skew > time.Minute || skew < -time.Minute {
					warns = append(warns, Warning{Code: "clock_skew", RequiresAck: true,
						Message: fmt.Sprintf("The device clock differs from this browser by %s. Check NTP on the device before arming.", agenda.FormatDelta(skew.Round(time.Second)))})
				}
			}
		}
		for _, run := range e.rt.History {
			if run.Status != StatusPending {
				warns = append(warns, Warning{Code: "history_present", RequiresAck: true,
					Message: "Some slots are already marked finished from an earlier run. Arm anyway (keep that history) or reset the show history first."})
				break
			}
		}
		if miss := missingAcks(warns, req.Acknowledge); len(miss) > 0 {
			err = newErr(ErrAckRequired, "%s", miss[0].Message)
			err.Details = map[string]any{"warnings": miss}
			return nil, nil
		}
		now := r.Agenda
		e.rt.Armed, e.rt.ArmedAt, e.rt.DisarmReason = true, &now, ""
		msg := "Armed: the schedule now drives the presenter display."
		if off := e.opt.Clock.Offset(); off != 0 {
			msg += " Rehearsal clock is active (" + agenda.FormatDelta(off.Round(time.Second)) + ")."
		}
		snap, cues := e.commitLocked(r, causeCommand)
		e.auditLocked(a, "set_armed", req.RequestID, nil, msg, r.Agenda)
		res = &RuntimeResult{Status: "armed", Message: msg, Runtime: snap.Runtime}
		return snap, cues
	})
	return res, err
}

// ResetRuntime clears show history (disarmed only).
func (e *Engine) ResetRuntime(a Actor, req ResetRequest) (res *RuntimeResult, err *Error) {
	e.do(func(r clock.Reading) (*Snapshot, []CueEvent) {
		if e.rt.Armed {
			err = newErr(ErrConflict, "Disarm the show before resetting its history.")
			return nil, nil
		}
		e.resetRuntimeLocked()
		snap, _ := e.commitLocked(r, causeCommand)
		e.auditLocked(a, "reset_runtime", req.RequestID, nil, "Show history cleared", r.Agenda)
		res = &RuntimeResult{Status: "reset", Message: "Show history cleared; every slot is pending again.", Runtime: snap.Runtime}
		return snap, nil
	})
	return res, err
}

func (e *Engine) resetRuntimeLocked() {
	e.rt.Current, e.rt.Hold, e.rt.LastEnded = nil, nil, nil
	e.rt.History = map[string]*SlotRun{}
}

// SetRehearsalClock shifts the agenda clock for a rehearsal (disarmed only).
// Changing it clears show history because every time reference moves.
func (e *Engine) SetRehearsalClock(a Actor, req RehearsalRequest) (res *RuntimeResult, err *Error) {
	e.do(func(r clock.Reading) (*Snapshot, []CueEvent) {
		if e.rt.Armed {
			err = newErr(ErrConflict, "Disarm the show before changing the rehearsal clock.")
			return nil, nil
		}
		var offset time.Duration
		msg := "Rehearsal clock cleared; agenda time follows the device clock."
		if strings.TrimSpace(req.AgendaTime) != "" {
			if e.agenda == nil {
				err = newErr(ErrConflict, "Load an agenda first.")
				return nil, nil
			}
			loc := e.locLocked()
			hint := e.agenda.Date
			if hint == "" && len(e.agenda.Slots) > 0 {
				hint = e.agenda.Slots[0].Start.In(loc).Format("2006-01-02")
			}
			t, perr := agenda.ParseLocalTime(req.AgendaTime, hint, loc)
			if perr != nil {
				err = newErr(ErrBadRequest, "agenda_time: %v", perr)
				return nil, nil
			}
			offset = t.Sub(r.Wall).Round(time.Second)
			msg = fmt.Sprintf("Rehearsal clock set: agenda time is now %s (%s from the device clock). Arm to run the rehearsal.", agenda.Clock(t, loc), agenda.FormatDelta(offset))
		}
		e.opt.Clock.SetOffset(offset)
		e.resetRuntimeLocked()
		r2 := clock.Reading{Agenda: r.Wall.Add(offset), Wall: r.Wall}
		snap, _ := e.commitLocked(r2, causeCommand)
		e.auditLocked(a, "set_rehearsal_clock", req.RequestID, nil, msg, r2.Agenda)
		res = &RuntimeResult{Status: "updated", Message: msg, Runtime: snap.Runtime}
		return snap, nil
	})
	return res, err
}

// KindReplace records an import or demo load (credited, never undoable).
const KindReplace = "replace"

// replaceAgendaLocked installs a new agenda (import or demo) and resets runtime.
// The change log restarts with one record crediting who replaced the agenda;
// undo cannot cross it.
func (e *Engine) replaceAgendaLocked(a Actor, ag *agenda.Agenda, at time.Time, summary string) {
	ag.ImportedAt = at
	agenda.SortSlots(ag.Slots)
	e.agenda = ag
	e.revision++ // outstanding previews become stale
	e.changes = []*ChangeRecord{{ID: fmt.Sprintf("c%d", e.revision), Revision: e.revision, At: at, Actor: a, Kind: KindReplace, Summary: summary}}
	e.resetRuntimeLocked()
}

// LoadDemoAgenda installs the synthetic agenda starting soon (disarmed only).
func (e *Engine) LoadDemoAgenda(a Actor, req DemoRequest) (res *RuntimeResult, err *Error) {
	start := 2
	if req.StartInMinutes != nil {
		start = *req.StartInMinutes
	}
	if start < -600 || start > 24*60 {
		return nil, newErr(ErrBadRequest, "start_in_minutes must be between -600 and 1440.")
	}
	tz := req.TimeZone
	if tz == "" {
		tz = e.opt.Config.Get().Event.DefaultTimeZone
	}
	loc, lerr := time.LoadLocation(tz)
	if lerr != nil || tz == "Local" {
		return nil, newErr(ErrBadRequest, "Unknown time zone %q.", tz)
	}
	e.do(func(r clock.Reading) (*Snapshot, []CueEvent) {
		if e.rt.Armed {
			err = newErr(ErrConflict, "Disarm the show before loading the demo agenda.")
			return nil, nil
		}
		first := r.Agenda.Add(time.Duration(start) * time.Minute).Truncate(time.Minute)
		if start >= 0 && first.Before(r.Agenda) {
			first = first.Add(time.Minute)
		}
		ag := DemoAgenda(first, loc)
		msg := fmt.Sprintf("Demo agenda loaded: %d slots starting %s (%s).", len(ag.Slots), agenda.Clock(first, loc), tz)
		e.replaceAgendaLocked(a, ag, r.Agenda, msg)
		snap, _ := e.commitLocked(r, causeCommand)
		e.auditLocked(a, "load_demo_agenda", req.RequestID, nil, msg, r.Agenda)
		res = &RuntimeResult{Status: "loaded", Message: msg, Runtime: snap.Runtime}
		return snap, nil
	})
	return res, err
}

// DemoAgenda builds the synthetic agenda (two presenters named Mark on purpose)
// with its first slot at first, keeping the original 08:30-based layout.
func DemoAgenda(first time.Time, loc *time.Location) *agenda.Agenda {
	type row struct {
		start, end int // minutes after the first slot
		title, who string
		typ        agenda.SlotType
	}
	rows := []row{
		{0, 15, "Welcome & goals", "Avery Lindqvist", agenda.TypeTalk},
		{15, 45, "2026 in review", "Jordan Okafor", agenda.TypeTalk},
		{45, 75, "Market outlook 2027", "Mark Reyes", agenda.TypeTalk},
		{75, 90, "Outlook Q&A", "", agenda.TypeQA},
		{90, 105, "Coffee break", "", agenda.TypeBreak},
		{105, 135, "Partner channel plan", "Priya Natarajan", agenda.TypeTalk},
		{135, 165, "Solutions roadmap", "Mark Tanaka", agenda.TypeTalk},
		{165, 180, "Customer story", "Lena Dubois", agenda.TypeTalk},
		{180, 210, "Pricing & packaging", "Sam Whitfield", agenda.TypeTalk},
		{210, 270, "Lunch", "", agenda.TypeBreak},
		{270, 315, "Regional breakouts readout", "Chen Wei", agenda.TypeTalk},
		{315, 345, "Enablement plan", "Rosa Martinez", agenda.TypeTalk},
		{360, 390, "Open Q&A", "", agenda.TypeQA},
		{390, 400, "Close", "Avery Lindqvist", agenda.TypeTalk},
	}
	ag := &agenda.Agenda{ID: agenda.NewID("a"), Label: "2027 Sales Strategy Meeting (demo)", TimeZone: loc.String(),
		Date: first.In(loc).Format("2006-01-02"), Source: "demo"}
	for _, rw := range rows {
		st := first.Add(time.Duration(rw.start) * time.Minute)
		en := first.Add(time.Duration(rw.end) * time.Minute)
		bs, be := st, en
		ag.Slots = append(ag.Slots, agenda.Slot{ID: agenda.NewID("s"), Title: rw.title, Presenter: rw.who, Type: rw.typ,
			Start: st, End: en, BaselineStart: &bs, BaselineEnd: &be})
	}
	return ag
}
