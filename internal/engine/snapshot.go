package engine

import (
	"fmt"
	"time"

	"c17timer/internal/agenda"
	"c17timer/internal/clock"
)

// Runtime view states.
const (
	StateNoAgenda    = "no_agenda"
	StateDisarmed    = "disarmed"
	StateBeforeStart = "before_start"
	StateActive      = "active"
	StateHeld        = "held"
	StateOvertime    = "overtime"
	StateGap         = "gap"
	StateIdleHold    = "idle_hold"
	StateEndOfDay    = "end_of_day"
)

// Snapshot is the full state sent to clients. Room views receive a projection.
type Snapshot struct {
	Seq        int64          `json:"seq"`
	Revision   int64          `json:"revision"`
	ServerTime time.Time      `json:"server_time"`
	DeviceTime time.Time      `json:"device_time"`
	Agenda     *AgendaView    `json:"agenda"`
	Runtime    RuntimeView    `json:"runtime"`
	LastChange *ChangeSummary `json:"last_change,omitempty"`
	Undo       *ChangeSummary `json:"undo,omitempty"`
	Clock      ClockView      `json:"clock"`
	Notices    []Notice       `json:"notices,omitempty"`
	Storage    string         `json:"storage_error,omitempty"`
}

// AgendaView is the agenda with runtime status per slot.
type AgendaView struct {
	ID       string     `json:"id"`
	Label    string     `json:"label"`
	Date     string     `json:"date,omitempty"`
	TimeZone string     `json:"time_zone"`
	Slots    []SlotView `json:"slots"`
}

// SlotView is one slot as clients see it.
type SlotView struct {
	ID            string     `json:"id"`
	Title         string     `json:"title"`
	Presenter     string     `json:"presenter,omitempty"`
	Type          string     `json:"type"`
	Notes         string     `json:"notes,omitempty"`
	Start         time.Time  `json:"start"`
	End           time.Time  `json:"end"`
	BaselineStart *time.Time `json:"baseline_start,omitempty"`
	BaselineEnd   *time.Time `json:"baseline_end,omitempty"`
	Status        string     `json:"status"`
	ActualStart   *time.Time `json:"actual_start,omitempty"`
	ActualEnd     *time.Time `json:"actual_end,omitempty"`
	Locked        bool       `json:"locked"`
	Edited        bool       `json:"edited"`
}

// CurrentView describes the live slot.
type CurrentView struct {
	SlotID      string    `json:"slot_id"`
	Title       string    `json:"title"`
	Presenter   string    `json:"presenter,omitempty"`
	Type        string    `json:"type"`
	ActivatedAt time.Time `json:"activated_at"`
	Manual      bool      `json:"manual"`
	Deadline    time.Time `json:"deadline"`
	RemainingMs int64     `json:"remaining_ms"`
	Overtime    bool      `json:"overtime"`
	Held        bool      `json:"held"`
	Countdown   bool      `json:"countdown"`
	Level       string    `json:"level"`
}

// SlotRef is a compact slot reference.
type SlotRef struct {
	SlotID    string    `json:"slot_id"`
	Title     string    `json:"title"`
	Presenter string    `json:"presenter,omitempty"`
	Type      string    `json:"type"`
	Start     time.Time `json:"start"`
	End       time.Time `json:"end"`
}

// ActionPreview tells a button what it would do right now.
type ActionPreview struct {
	Available     bool       `json:"available"`
	Target        *SlotRef   `json:"target,omitempty"`
	Deadline      *time.Time `json:"deadline,omitempty"`
	GainedSeconds int64      `json:"gained_seconds,omitempty"`
	Overdue       bool       `json:"overdue,omitempty"`
	Skips         []string   `json:"skips,omitempty"`
	Message       string     `json:"message"`
}

// RuntimeView is the live-show state.
type RuntimeView struct {
	Armed          bool           `json:"armed"`
	State          string         `json:"state"`
	DisarmReason   string         `json:"disarm_reason,omitempty"`
	Current        *CurrentView   `json:"current,omitempty"`
	Next           *SlotRef       `json:"next,omitempty"`
	Hold           *Hold          `json:"hold,omitempty"`
	Muted          bool           `json:"muted"`
	Level          string         `json:"level"`
	OffsetSeconds  *int64         `json:"schedule_offset_seconds,omitempty"`
	WouldBeActive  *SlotRef       `json:"would_be_active,omitempty"`
	NextAction     *ActionPreview `json:"next_action,omitempty"`
	ReleaseAction  *ActionPreview `json:"release_action,omitempty"`
	LastEnded      *Ended         `json:"last_ended,omitempty"`
	HistoryPresent bool           `json:"history_present"`
}

// ChangeSummary describes a committed change.
type ChangeSummary struct {
	ID       string    `json:"id"`
	Revision int64     `json:"revision"`
	At       time.Time `json:"at"`
	Actor    string    `json:"actor"`
	Origin   string    `json:"origin"`
	Kind     string    `json:"kind"`
	Summary  string    `json:"summary"`
}

// ClockView reports clock health.
type ClockView struct {
	Valid                  bool              `json:"valid"`
	RehearsalOffsetSeconds int64             `json:"rehearsal_offset_seconds"`
	LastCorrection         *clock.Correction `json:"last_correction,omitempty"`
}

func ref(s agenda.Slot) *SlotRef {
	return &SlotRef{SlotID: s.ID, Title: s.Title, Presenter: s.Presenter, Type: string(s.Type), Start: s.Start, End: s.End}
}

func summarize(c *ChangeRecord) *ChangeSummary {
	if c == nil {
		return nil
	}
	return &ChangeSummary{ID: c.ID, Revision: c.Revision, At: c.At, Actor: c.Actor.Name(), Origin: c.Actor.Origin, Kind: c.Kind, Summary: c.Summary}
}

func (e *Engine) snapshotLocked(r clock.Reading) *Snapshot {
	e.seq++
	now := r.Agenda
	cfg := e.opt.Config.Get()
	s := &Snapshot{
		Seq: e.seq, Revision: e.revision, ServerTime: now, DeviceTime: r.Wall,
		Clock:   ClockView{Valid: e.opt.Clock.Valid(), RehearsalOffsetSeconds: int64(e.opt.Clock.Offset() / time.Second), LastCorrection: e.opt.Clock.LastCorrection()},
		Notices: append([]Notice(nil), e.notices...), Storage: e.storeErr,
	}
	if len(e.changes) > 0 {
		s.LastChange = summarize(e.changes[len(e.changes)-1])
	}
	s.Undo = summarize(e.undoTargetLocked())
	rv := RuntimeView{Armed: e.rt.Armed, DisarmReason: e.rt.DisarmReason, Hold: e.rt.Hold, Muted: e.rt.Muted, Level: "idle", LastEnded: e.rt.LastEnded}
	for _, run := range e.rt.History {
		if run.Status != StatusPending {
			rv.HistoryPresent = true
			break
		}
	}
	if e.agenda == nil {
		rv.State = StateNoAgenda
		s.Runtime = rv
		return s
	}
	loc := e.locLocked()
	av := &AgendaView{ID: e.agenda.ID, Label: e.agenda.Label, Date: e.agenda.Date, TimeZone: e.agenda.TimeZone}
	for _, sl := range e.agenda.Slots {
		v := SlotView{ID: sl.ID, Title: sl.Title, Presenter: sl.Presenter, Type: string(sl.Type), Notes: sl.Notes,
			Start: sl.Start, End: sl.End, BaselineStart: sl.BaselineStart, BaselineEnd: sl.BaselineEnd, Status: e.rt.status(sl.ID)}
		if run := e.rt.History[sl.ID]; run != nil {
			v.ActualStart, v.ActualEnd = run.ActualStart, run.ActualEnd
		}
		v.Locked = e.rt.Armed && e.rt.done(sl.ID)
		v.Edited = sl.BaselineStart == nil || !sl.BaselineStart.Equal(sl.Start) || sl.BaselineEnd == nil || !sl.BaselineEnd.Equal(sl.End)
		av.Slots = append(av.Slots, v)
	}
	s.Agenda = av

	st := e.stateLocked()
	if !e.rt.Armed {
		rv.State = StateDisarmed
		if sl, ok := scheduledAt(e.agenda.Slots, now); ok {
			rv.WouldBeActive = ref(sl)
		}
		for _, sl := range e.agenda.Slots {
			if sl.Start.After(now) {
				rv.Next = ref(sl)
				break
			}
		}
		s.Runtime = rv
		return s
	}

	if cur := e.rt.Current; cur != nil {
		if sl, ok := e.slotLocked(cur.SlotID); ok {
			remaining := sl.End.Sub(now)
			held := e.rt.Hold != nil && e.rt.Hold.SlotID == sl.ID
			cv := &CurrentView{SlotID: sl.ID, Title: sl.Title, Presenter: sl.Presenter, Type: string(sl.Type),
				ActivatedAt: cur.Since, Manual: cur.Manual, Deadline: sl.End, RemainingMs: remaining.Milliseconds(),
				Overtime: remaining <= 0, Held: held, Countdown: cfg.Cues.AppliesTo(string(sl.Type)), Level: cfg.Cues.LevelFor(remaining)}
			rv.Current = cv
			rv.Level = cv.Level
			switch {
			case remaining <= 0:
				rv.State = StateOvertime
			case held:
				rv.State = StateHeld
			default:
				rv.State = StateActive
			}
			if sl.BaselineEnd != nil {
				off := int64(sl.End.Sub(*sl.BaselineEnd) / time.Second)
				rv.OffsetSeconds = &off
			}
		}
	}
	if rv.Current == nil {
		switch {
		case e.rt.Hold != nil:
			rv.State = StateIdleHold
		default:
			rv.State = StateEndOfDay
			started := false
			for _, sl := range e.agenda.Slots {
				if e.rt.done(sl.ID) || !sl.Start.After(now) {
					started = true
				}
			}
			for _, sl := range e.agenda.Slots {
				if !e.rt.done(sl.ID) && sl.Start.After(now) {
					rv.State = StateGap
					if !started {
						rv.State = StateBeforeStart
					}
					break
				}
			}
		}
	}
	// Next upcoming slot (for "Up next" / "Next at HH:MM").
	if t, ok := st.nextTarget(); ok {
		rv.Next = ref(t)
	}
	rv.NextAction = e.previewNextLocked(now, loc)
	rv.ReleaseAction = e.previewReleaseLocked(now, loc)
	s.Runtime = rv
	return s
}

func (e *Engine) previewNextLocked(now time.Time, loc *time.Location) *ActionPreview {
	sim := &evalState{slots: e.agenda.Slots, rt: e.rt.clone(), cues: e.opt.Config.Get().Cues}
	target, ok := sim.nextTarget()
	if !ok {
		if e.rt.Current != nil {
			return &ActionPreview{Available: true, Message: "Next ends the current slot; nothing else is scheduled."}
		}
		return &ActionPreview{Available: false, Message: "Nothing left to start."}
	}
	skipped, overdue := sim.advance(now, target)
	ap := &ActionPreview{Available: true, Target: ref(target), Overdue: overdue, Skips: skipped}
	d := target.End
	ap.Deadline = &d
	if target.Start.After(now) {
		ap.GainedSeconds = int64(target.Start.Sub(now) / time.Second)
	}
	name := displayName(target)
	switch {
	case overdue:
		ap.Message = fmt.Sprintf("Next → %s · scheduled end %s has passed (starts held, shows TIME)", name, agenda.Clock(target.End, loc))
	case ap.GainedSeconds >= 60:
		ap.Message = fmt.Sprintf("Next → %s · ends %s (+%d min)", name, agenda.Clock(target.End, loc), ap.GainedSeconds/60)
	default:
		ap.Message = fmt.Sprintf("Next → %s · ends %s", name, agenda.Clock(target.End, loc))
	}
	return ap
}

func (e *Engine) previewReleaseLocked(now time.Time, loc *time.Location) *ActionPreview {
	if e.rt.Hold == nil {
		return nil
	}
	sim := &evalState{slots: e.agenda.Slots, rt: e.rt.clone(), cues: e.opt.Config.Get().Cues}
	before := map[string]string{}
	for _, s := range sim.slots {
		before[s.ID] = sim.rt.status(s.ID)
	}
	sim.rt.Hold = nil
	sim.evaluate(now, causeCommand)
	ap := &ActionPreview{Available: true}
	for _, s := range sim.slots {
		if before[s.ID] == StatusPending && sim.rt.status(s.ID) == StatusMissed {
			ap.Skips = append(ap.Skips, s.ID)
		}
	}
	if cur := sim.rt.Current; cur != nil {
		t, _ := sim.slot(cur.SlotID)
		ap.Target = ref(t)
		d := t.End
		ap.Deadline = &d
		if e.rt.Current != nil && e.rt.Current.SlotID == t.ID {
			ap.Message = fmt.Sprintf("Release → %s continues; hands off automatically at %s", displayName(t), agenda.Clock(t.End, loc))
		} else {
			ap.Message = fmt.Sprintf("Release → jumps to the schedule: %s (until %s)", displayName(t), agenda.Clock(t.End, loc))
		}
	} else {
		ap.Message = "Release → nothing is scheduled right now"
		if t, ok := sim.nextTarget(); ok {
			ap.Message = fmt.Sprintf("Release → idle until %s (%s)", agenda.Clock(t.Start, loc), displayName(t))
		}
	}
	if n := len(ap.Skips); n > 0 {
		ap.Message += fmt.Sprintf("; skips %d slot(s)", n)
	}
	return ap
}

// displayName is the name used in buttons and read-backs: the presenter for
// talks, otherwise the title.
func displayName(s agenda.Slot) string {
	if s.Presenter != "" && s.Type != agenda.TypeBreak {
		return s.Presenter
	}
	return s.Title
}

// ForRole returns the projection a role may see. Viewers and the public room
// view never receive private notes, notices or change attribution.
func (s *Snapshot) ForRole(r Role) *Snapshot {
	if r >= RoleOperator || s == nil {
		return s
	}
	c := *s
	c.Notices, c.Storage, c.LastChange, c.Undo = nil, "", nil, nil
	c.Runtime.NextAction, c.Runtime.ReleaseAction = nil, nil
	if s.Agenda != nil {
		av := *s.Agenda
		av.Slots = make([]SlotView, len(s.Agenda.Slots))
		for i, sl := range s.Agenda.Slots {
			sl.Notes = ""
			av.Slots[i] = sl
		}
		c.Agenda = &av
	}
	return &c
}

// WithoutPresenters removes presenter names (room view with presenters hidden).
func (s *Snapshot) WithoutPresenters() *Snapshot {
	if s == nil {
		return nil
	}
	c := *s
	if s.Agenda != nil {
		av := *s.Agenda
		av.Slots = make([]SlotView, len(s.Agenda.Slots))
		for i, sl := range s.Agenda.Slots {
			sl.Presenter = ""
			av.Slots[i] = sl
		}
		c.Agenda = &av
	}
	if s.Runtime.Current != nil {
		cur := *s.Runtime.Current
		cur.Presenter = ""
		c.Runtime.Current = &cur
	}
	for _, p := range []**SlotRef{&c.Runtime.Next, &c.Runtime.WouldBeActive} {
		if *p != nil {
			r := **p
			r.Presenter = ""
			*p = &r
		}
	}
	return &c
}
