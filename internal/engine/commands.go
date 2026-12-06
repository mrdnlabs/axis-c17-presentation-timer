package engine

import (
	"bytes"
	"encoding/json"
	"strconv"
	"sync"
	"time"

	"c17timer/internal/agenda"
	"c17timer/internal/clock"
)

// Command is one entry in the shared command layer. HTTP, MCP and the voice
// bridge all dispatch through Engine.Execute, so behaviour cannot diverge.
type Command struct {
	Name     string
	MinRole  Role
	Mutating bool
	// MutatesIf, when set, decides per call whether it mutates (e.g. only with
	// apply=true); request-id dedupe applies only to mutating calls.
	MutatesIf   func(raw json.RawMessage) bool
	Voice       bool // offered to the voice assistant
	Description string
	Schema      map[string]any // JSON Schema of the input object
	Run         func(a Actor, raw json.RawMessage) (any, *Error)
}

type requestCache struct {
	mu    sync.Mutex
	max   int
	ttl   time.Duration
	order []string
	m     map[string]cachedResult
}

type cachedResult struct {
	cmd    string
	at     time.Time
	result any
}

func newRequestCache(max int, ttl time.Duration) *requestCache {
	return &requestCache{max: max, ttl: ttl, m: map[string]cachedResult{}}
}

func (c *requestCache) get(id string, now time.Time) (cachedResult, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r, ok := c.m[id]
	if !ok || now.Sub(r.at) > c.ttl {
		return cachedResult{}, false
	}
	return r, true
}

func (c *requestCache) put(id, cmd string, now time.Time, result any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.m[id]; !ok {
		c.order = append(c.order, id)
	}
	c.m[id] = cachedResult{cmd: cmd, at: now, result: result}
	for len(c.order) > c.max {
		delete(c.m, c.order[0])
		c.order = c.order[1:]
	}
}

// Decode strictly decodes a JSON object into T; unknown fields are rejected.
func Decode[T any](raw json.RawMessage) (T, *Error) {
	var v T
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		raw = []byte("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil {
		return v, newErr(ErrBadRequest, "Invalid input: %v", err)
	}
	if dec.More() {
		return v, newErr(ErrBadRequest, "Invalid input: unexpected data after the JSON object.")
	}
	return v, nil
}

// Register adds a command (used by the server for config, test and voice commands).
func (e *Engine) Register(c Command) {
	e.subMu.Lock()
	defer e.subMu.Unlock()
	if e.commands == nil {
		e.commands = map[string]Command{}
	}
	if _, dup := e.commands[c.Name]; !dup {
		e.order = append(e.order, c.Name)
	}
	e.commands[c.Name] = c
}

// Commands lists registered commands in registration order.
func (e *Engine) Commands() []Command {
	e.subMu.Lock()
	defer e.subMu.Unlock()
	out := make([]Command, 0, len(e.order))
	for _, n := range e.order {
		out = append(out, e.commands[n])
	}
	return out
}

// Execute runs a command for an actor: role check, request-id dedupe, run.
func (e *Engine) Execute(a Actor, name string, raw json.RawMessage) (any, *Error) {
	e.subMu.Lock()
	c, ok := e.commands[name]
	e.subMu.Unlock()
	if !ok {
		return nil, newErr(ErrNotFound, "Unknown command %q.", name)
	}
	if a.Role < c.MinRole {
		return nil, newErr(ErrForbidden, "%s requires the %s role (you have %s).", name, c.MinRole, a.Role)
	}
	reqID := ""
	mutating := c.Mutating
	if c.MutatesIf != nil {
		mutating = c.MutatesIf(raw)
	}
	if mutating {
		var probe struct {
			RequestID string `json:"request_id"`
		}
		_ = json.Unmarshal(raw, &probe)
		reqID = probe.RequestID
		if len(reqID) > 128 {
			return nil, newErr(ErrBadRequest, "request_id is longer than 128 characters.")
		}
		if reqID != "" {
			if prev, ok := e.requests.get(reqID, time.Now()); ok {
				if prev.cmd != name {
					return nil, newErr(ErrConflict, "request_id %q was already used for %s.", reqID, prev.cmd)
				}
				return prev.result, nil
			}
		}
	}
	res, err := c.Run(a, raw)
	if err == nil && reqID != "" {
		e.requests.put(reqID, name, time.Now(), res)
	}
	return res, err
}

// --- read-only views -------------------------------------------------------

// ScheduleSlot is one slot in list_schedule.
type ScheduleSlot struct {
	ID                 string    `json:"id"`
	Title              string    `json:"title"`
	Presenter          string    `json:"presenter,omitempty"`
	Type               string    `json:"type"`
	Notes              string    `json:"notes,omitempty"`
	Start              time.Time `json:"start"`
	End                time.Time `json:"end"`
	StartLocal         string    `json:"start_local"`
	EndLocal           string    `json:"end_local"`
	BaselineStartLocal string    `json:"baseline_start_local,omitempty"`
	BaselineEndLocal   string    `json:"baseline_end_local,omitempty"`
	Status             string    `json:"status"`
	Locked             bool      `json:"locked"`
}

// ScheduleView is the result of list_schedule.
type ScheduleView struct {
	Revision   int64          `json:"revision"`
	Label      string         `json:"label"`
	Date       string         `json:"date,omitempty"`
	TimeZone   string         `json:"time_zone"`
	ServerTime time.Time      `json:"server_time"`
	NowLocal   string         `json:"now_local"`
	Slots      []ScheduleSlot `json:"slots"`
}

// RuntimeInfo is the result of get_runtime.
type RuntimeInfo struct {
	Revision   int64       `json:"revision"`
	ServerTime time.Time   `json:"server_time"`
	NowLocal   string      `json:"now_local,omitempty"`
	Label      string      `json:"label,omitempty"`
	TimeZone   string      `json:"time_zone,omitempty"`
	Runtime    RuntimeView `json:"runtime"`
	Clock      ClockView   `json:"clock"`
	Summary    string      `json:"summary"`
}

func (e *Engine) listSchedule(role Role, includeNotes bool) (*ScheduleView, *Error) {
	var out *ScheduleView
	var err *Error
	e.do(func(r clock.Reading) (*Snapshot, []CueEvent) {
		if e.agenda == nil {
			err = newErr(ErrConflict, "No agenda is loaded.")
			return nil, nil
		}
		loc := e.locLocked()
		out = &ScheduleView{Revision: e.revision, Label: e.agenda.Label, Date: e.agenda.Date, TimeZone: e.agenda.TimeZone,
			ServerTime: r.Agenda, NowLocal: agenda.Clock(r.Agenda, loc), Slots: []ScheduleSlot{}}
		for _, s := range e.agenda.Slots {
			v := ScheduleSlot{ID: s.ID, Title: s.Title, Presenter: s.Presenter, Type: string(s.Type), Start: s.Start, End: s.End,
				StartLocal: agenda.Clock(s.Start, loc), EndLocal: agenda.Clock(s.End, loc), Status: e.rt.status(s.ID), Locked: e.rt.Armed && e.rt.done(s.ID)}
			if includeNotes && role >= RoleOperator {
				v.Notes = s.Notes
			}
			if s.BaselineStart != nil && !s.BaselineStart.Equal(s.Start) {
				v.BaselineStartLocal = agenda.Clock(*s.BaselineStart, loc)
			}
			if s.BaselineEnd != nil && !s.BaselineEnd.Equal(s.End) {
				v.BaselineEndLocal = agenda.Clock(*s.BaselineEnd, loc)
			}
			out.Slots = append(out.Slots, v)
		}
		return nil, nil
	})
	return out, err
}

func (e *Engine) runtimeInfo(role Role) *RuntimeInfo {
	snap := e.Snapshot().ForRole(role)
	info := &RuntimeInfo{Revision: snap.Revision, ServerTime: snap.ServerTime, Runtime: snap.Runtime, Clock: snap.Clock}
	if snap.Agenda != nil {
		info.Label, info.TimeZone = snap.Agenda.Label, snap.Agenda.TimeZone
		if loc, err := time.LoadLocation(snap.Agenda.TimeZone); err == nil {
			info.NowLocal = snap.ServerTime.In(loc).Format("15:04:05")
			info.Summary = describeRuntime(snap.Runtime, loc)
		}
	} else {
		info.Summary = "No agenda is loaded."
	}
	return info
}

func describeRuntime(rv RuntimeView, loc *time.Location) string {
	name := func(t, p string) string {
		if p != "" {
			return p + " (" + t + ")"
		}
		return t
	}
	switch rv.State {
	case StateDisarmed:
		return "The show is disarmed; nothing drives the presenter display."
	case StateActive, StateHeld, StateOvertime:
		c := rv.Current
		s := "Live: " + name(c.Title, c.Presenter) + ", ends " + c.Deadline.In(loc).Format("15:04")
		if c.Overtime {
			s += " (over time, showing TIME)"
		} else {
			s += " (" + formatRemaining(time.Duration(c.RemainingMs)*time.Millisecond) + " left)"
		}
		if c.Held {
			s += "; on hold"
		}
		if rv.Next != nil {
			s += ". Next: " + name(rv.Next.Title, rv.Next.Presenter) + " at " + rv.Next.Start.In(loc).Format("15:04")
		}
		return s + "."
	case StateGap, StateBeforeStart:
		if rv.Next != nil {
			return "Nothing is live. Next: " + name(rv.Next.Title, rv.Next.Presenter) + " at " + rv.Next.Start.In(loc).Format("15:04") + "."
		}
	case StateIdleHold:
		return "On hold between slots; the next slot will not start automatically."
	case StateEndOfDay:
		return "The agenda has finished."
	}
	return "State: " + rv.State + "."
}

func formatRemaining(d time.Duration) string {
	d = d.Round(time.Second)
	h := int(d / time.Hour)
	m := int((d % time.Hour) / time.Minute)
	s := int((d % time.Minute) / time.Second)
	switch {
	case h > 0:
		return strconv.Itoa(h) + " h " + strconv.Itoa(m) + " min"
	case m == 0:
		return strconv.Itoa(s) + " s"
	}
	return strconv.Itoa(m) + " min " + strconv.Itoa(s) + " s"
}

// FindSlots returns slots matching a title/presenter query (for grounding).
func (e *Engine) FindSlots(query string) []SlotRef {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.agenda == nil {
		return []SlotRef{}
	}
	m := e.matchLocked(query)
	if m == nil {
		m = []SlotRef{}
	}
	return m
}

// --- registration ------------------------------------------------------------

func obj(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func str(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
func boolean(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}
func strEnum(desc string, vals ...string) map[string]any {
	return map[string]any{"type": "string", "enum": vals, "description": desc}
}

var (
	propRequestID = str("Client-generated unique id; repeating it returns the original result instead of applying twice.")
	propAck       = map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Warning codes the user has explicitly confirmed (from a previous ack_required error)."}
	propRevision  = map[string]any{"type": "integer", "description": "Schedule revision the caller last saw; the call fails if it changed."}
)

func (e *Engine) registerCore() {
	e.Register(Command{Name: "get_runtime", MinRole: RolePublic, Voice: true,
		Description: "Current live state: what is live, time left, what is next, hold/mute/armed, and what Next or Release would do.",
		Schema:      obj(map[string]any{}),
		Run: func(a Actor, raw json.RawMessage) (any, *Error) {
			if _, err := Decode[struct{}](raw); err != nil {
				return nil, err
			}
			return e.runtimeInfo(a.Role), nil
		}})
	e.Register(Command{Name: "list_schedule", MinRole: RoleViewer, Voice: true,
		Description: "The agenda with stable slot ids, edited and original local times, type, presenter and runtime status.",
		Schema:      obj(map[string]any{"include_notes": boolean("Include private notes (operator role only).")}),
		Run: func(a Actor, raw json.RawMessage) (any, *Error) {
			req, err := Decode[struct {
				IncludeNotes bool `json:"include_notes"`
			}](raw)
			if err != nil {
				return nil, err
			}
			return e.listSchedule(a.Role, req.IncludeNotes)
		}})
	e.Register(Command{Name: "find_slots", MinRole: RoleViewer, Voice: true,
		Description: "Find slots by title or presenter name. More than one match means the request is ambiguous: ask the user which one.",
		Schema:      obj(map[string]any{"query": str("Words from a title or presenter name, e.g. \"Mark\" or \"lunch\".")}, "query"),
		Run: func(a Actor, raw json.RawMessage) (any, *Error) {
			req, err := Decode[struct {
				Query string `json:"query"`
			}](raw)
			if err != nil {
				return nil, err
			}
			if req.Query == "" {
				return nil, newErr(ErrBadRequest, "query is required.")
			}
			return map[string]any{"matches": e.FindSlots(req.Query)}, nil
		}})
	changeProps := map[string]any{
		"kind":              strEnum("shift: move selected endpoints by a signed delta; set_times: set one slot's start/end; insert_slot; remove_slot; update_slot: title/presenter/type/notes; undo: revert the latest (or change_id) edit.", KindShift, KindSetTimes, KindInsert, KindRemove, KindUpdate, KindUndo),
		"slots":             map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "shift: whole slots (both start and end move) by id, or exact title/presenter."},
		"endpoints":         map[string]any{"type": "array", "description": "shift: single boundaries, e.g. only the start of Lunch.", "items": obj(map[string]any{"slot": str("Slot id or exact title/presenter."), "edge": strEnum("Which boundary.", "start", "end")}, "slot", "edge")},
		"delta_minutes":     map[string]any{"type": "number", "description": "shift: signed minutes (+ later, - earlier)."},
		"delta_seconds":     map[string]any{"type": "integer", "description": "shift: signed seconds (alternative to delta_minutes)."},
		"include_following": boolean("shift: also move every endpoint after the latest selected one (\"shift following\")."),
		"slot":              str("set_times/remove_slot/update_slot: the slot id or exact title/presenter."),
		"start":             str("set_times/insert_slot: local time HH:MM in the agenda time zone, or ISO 8601."),
		"end":               str("set_times/insert_slot: local time HH:MM in the agenda time zone, or ISO 8601."),
		"title":             str("insert_slot/update_slot: title."),
		"presenter":         str("insert_slot/update_slot: presenter name."),
		"type":              strEnum("insert_slot/update_slot: slot type.", "talk", "break", "qa", "other"),
		"notes":             str("insert_slot/update_slot: private notes (never shown on the projector)."),
		"change_id":         str("undo: a specific recent change id; default is the latest change."),
	}
	e.Register(Command{Name: "preview_change", MinRole: RoleViewer, Voice: true,
		Description: "Preview a schedule change without applying it. Returns the exact diff, a plain-language read-back, conflicts, warnings and a short-lived preview_token for apply_change.",
		Schema:      obj(changeProps, "kind"),
		Run: func(a Actor, raw json.RawMessage) (any, *Error) {
			req, err := Decode[ChangeRequest](raw)
			if err != nil {
				return nil, err
			}
			return e.PreviewChange(a, req)
		}})
	e.registerSlotCRUD(changeProps)
	e.Register(Command{Name: "apply_change", MinRole: RoleOperator, Mutating: true, Voice: true,
		Description: "Apply a previewed change atomically. Fails with stale_preview if the schedule changed since the preview, or ack_required if a warning needs explicit confirmation.",
		Schema: obj(map[string]any{"preview_token": str("Token from preview_change."), "expected_revision": propRevision,
			"request_id": propRequestID, "acknowledge": propAck}, "preview_token"),
		Run: func(a Actor, raw json.RawMessage) (any, *Error) {
			req, err := Decode[ApplyRequest](raw)
			if err != nil {
				return nil, err
			}
			return e.ApplyChange(a, req)
		}})
	e.Register(Command{Name: "undo_change", MinRole: RoleOperator, Mutating: true,
		Description: "Undo the latest schedule edit (or change_id) as a new revision. Never rewinds real time or replays cues.",
		Schema: obj(map[string]any{"change_id": str("Recent change id; default latest."), "expected_revision": propRevision,
			"request_id": propRequestID, "acknowledge": propAck}),
		Run: func(a Actor, raw json.RawMessage) (any, *Error) {
			req, err := Decode[UndoRequest](raw)
			if err != nil {
				return nil, err
			}
			return e.UndoChange(a, req)
		}})
	e.Register(Command{Name: "set_hold", MinRole: RoleOperator, Mutating: true, Voice: true,
		Description: "Hold (held=true) stops the automatic handoff of the live slot; the countdown keeps running and then shows TIME. held=false releases and follows the schedule again.",
		Schema:      obj(map[string]any{"held": boolean("true to hold, false to release."), "request_id": propRequestID}, "held"),
		Run: func(a Actor, raw json.RawMessage) (any, *Error) {
			req, err := Decode[HoldRequest](raw)
			if err != nil {
				return nil, err
			}
			return e.SetHold(a, req)
		}})
	e.Register(Command{Name: "advance", MinRole: RoleOperator, Mutating: true, Voice: true,
		Description: "Next: end the live slot now and start the next uncompleted slot, keeping its scheduled end.",
		Schema: obj(map[string]any{"expected_current_slot_id": str("The live slot id the caller saw; protects against double presses. Use \"\" when nothing was live."),
			"to_slot":    str("Optional explicit target (id or exact name); skipping slots needs acknowledge [\"skips_slots\"]."),
			"request_id": propRequestID, "acknowledge": propAck}),
		Run: func(a Actor, raw json.RawMessage) (any, *Error) {
			req, err := Decode[AdvanceRequest](raw)
			if err != nil {
				return nil, err
			}
			return e.Advance(a, req)
		}})
	e.Register(Command{Name: "set_muted", MinRole: RoleOperator, Mutating: true, Voice: true,
		Description: "Mute or unmute cue audio (chimes). Display and light cues continue.",
		Schema:      obj(map[string]any{"muted": boolean("true to mute, false to unmute."), "request_id": propRequestID}, "muted"),
		Run: func(a Actor, raw json.RawMessage) (any, *Error) {
			req, err := Decode[MuteRequest](raw)
			if err != nil {
				return nil, err
			}
			return e.SetMuted(a, req)
		}})
	e.Register(Command{Name: "set_armed", MinRole: RoleOperator, Mutating: true,
		Description: "Arm (the schedule drives the presenter display) or disarm (rehearsal-safe; nothing drives outputs).",
		Schema: obj(map[string]any{"armed": boolean("true to arm, false to disarm."), "client_time": str("Caller's current time (ISO 8601) for a clock-skew check."),
			"request_id": propRequestID, "acknowledge": propAck}, "armed"),
		Run: func(a Actor, raw json.RawMessage) (any, *Error) {
			req, err := Decode[ArmRequest](raw)
			if err != nil {
				return nil, err
			}
			return e.SetArmed(a, req)
		}})
	e.Register(Command{Name: "validate_import", MinRole: RoleOperator,
		Description: "Validate an agenda CSV (start,end,title[,presenter,type,date,notes]) without changing anything; returns row-numbered problems and an import_token when valid.",
		Schema: obj(map[string]any{"csv": str("CSV text (UTF-8)."), "time_zone": str("Event IANA time zone, e.g. America/Chicago (never guessed)."),
			"date": str("YYYY-MM-DD used when rows carry only times."), "label": str("Agenda label."), "filename": str("Original file name.")}, "csv", "time_zone"),
		Run: func(a Actor, raw json.RawMessage) (any, *Error) {
			req, err := Decode[ImportRequest](raw)
			if err != nil {
				return nil, err
			}
			return e.ValidateImport(a, req)
		}})
	e.Register(Command{Name: "apply_import", MinRole: RoleOperator, Mutating: true,
		Description: "Replace the schedule with a validated import. While armed this needs replace_live=true and the admin role.",
		Schema:      obj(map[string]any{"import_token": str("Token from validate_import."), "replace_live": boolean("Confirm replacing a running show's schedule."), "request_id": propRequestID}, "import_token"),
		Run: func(a Actor, raw json.RawMessage) (any, *Error) {
			req, err := Decode[ApplyImportRequest](raw)
			if err != nil {
				return nil, err
			}
			return e.ApplyImport(a, req)
		}})
	e.Register(Command{Name: "reset_runtime", MinRole: RoleOperator, Mutating: true,
		Description: "Clear show history (which slots ran) while disarmed, e.g. after a rehearsal.",
		Schema:      obj(map[string]any{"request_id": propRequestID}),
		Run: func(a Actor, raw json.RawMessage) (any, *Error) {
			req, err := Decode[ResetRequest](raw)
			if err != nil {
				return nil, err
			}
			return e.ResetRuntime(a, req)
		}})
	e.Register(Command{Name: "set_rehearsal_clock", MinRole: RoleAdmin, Mutating: true,
		Description: "Rehearsal: make agenda time start at agenda_time (HH:MM on the agenda date or ISO 8601); empty clears it. Disarmed only; clears show history.",
		Schema:      obj(map[string]any{"agenda_time": str("Agenda time to rehearse from, or empty to clear."), "request_id": propRequestID}),
		Run: func(a Actor, raw json.RawMessage) (any, *Error) {
			req, err := Decode[RehearsalRequest](raw)
			if err != nil {
				return nil, err
			}
			return e.SetRehearsalClock(a, req)
		}})
	e.Register(Command{Name: "load_demo_agenda", MinRole: RoleAdmin, Mutating: true,
		Description: "Replace the schedule with the synthetic demo agenda starting in N minutes (disarmed only).",
		Schema: obj(map[string]any{"start_in_minutes": map[string]any{"type": "integer", "description": "Minutes from now until the first slot (negative starts mid-agenda)."},
			"time_zone": str("IANA time zone; default from settings."), "request_id": propRequestID}),
		Run: func(a Actor, raw json.RawMessage) (any, *Error) {
			req, err := Decode[DemoRequest](raw)
			if err != nil {
				return nil, err
			}
			return e.LoadDemoAgenda(a, req)
		}})
}
