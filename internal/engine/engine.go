package engine

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"c17timer/internal/agenda"
	"c17timer/internal/clock"
	"c17timer/internal/config"
)

// PersistVersion is the data version of the persisted engine state.
const PersistVersion = 1

// Persisted is everything the engine needs to recover after a restart.
type Persisted struct {
	DataVersion            int             `json:"data_version"`
	SavedAt                time.Time       `json:"saved_at"`
	Agenda                 *agenda.Agenda  `json:"agenda"`
	Revision               int64           `json:"revision"`
	Runtime                *Runtime        `json:"runtime"`
	Changes                []*ChangeRecord `json:"changes"`
	RehearsalOffsetSeconds int64           `json:"rehearsal_offset_seconds"`
}

// AuditRecord is one committed command, written to the audit ring.
type AuditRecord struct {
	At        time.Time `json:"at"`
	Actor     string    `json:"actor"`
	Role      string    `json:"role"`
	Origin    string    `json:"origin"`
	Client    string    `json:"client,omitempty"`
	Op        string    `json:"op"`
	RequestID string    `json:"request_id,omitempty"`
	Revision  int64     `json:"revision"`
	SlotIDs   []string  `json:"slot_ids,omitempty"`
	Summary   string    `json:"summary"`
}

// Options wire the engine to its environment.
type Options struct {
	Clock   *clock.AgendaClock
	Config  *config.Store
	Persist func(*Persisted) error
	Audit   func(AuditRecord)
	Logf    func(format string, args ...any)
	// Preflight returns extra arm warnings (e.g. the device's NTP state). It is
	// called before the engine lock is taken because it may do device I/O.
	Preflight func() []Warning
}

// Engine owns agenda, runtime, previews and the change log. All exported
// methods are safe for concurrent use.
type Engine struct {
	mu       sync.Mutex
	opt      Options
	agenda   *agenda.Agenda
	revision int64
	seq      int64
	rt       *Runtime
	changes  []*ChangeRecord
	previews map[string]*storedPreview
	imports  map[string]*storedImport
	requests *requestCache
	notices  []Notice
	storeErr string
	viewKey  string // derived state last published (overtime, level, Next gain)

	subMu    sync.Mutex // guards subs, cueSubs, commands, order
	subs     []func(*Snapshot)
	cueSubs  []func(CueEvent)
	commands map[string]Command
	order    []string
}

const (
	maxChanges  = 50
	maxNotices  = 12
	previewTTL  = 2 * time.Minute
	maxPreviews = 64
)

// New returns an engine with an empty agenda, disarmed.
func New(opt Options) *Engine {
	if opt.Logf == nil {
		opt.Logf = func(string, ...any) {}
	}
	if opt.Persist == nil {
		opt.Persist = func(*Persisted) error { return nil }
	}
	if opt.Audit == nil {
		opt.Audit = func(AuditRecord) {}
	}
	e := &Engine{
		opt:      opt,
		rt:       &Runtime{History: map[string]*SlotRun{}},
		previews: map[string]*storedPreview{},
		imports:  map[string]*storedImport{},
		requests: newRequestCache(256, 10*time.Minute),
	}
	e.registerCore()
	return e
}

// Restore loads persisted state after a restart and recomputes the runtime
// against the current clock without playing any missed cues.
func (e *Engine) Restore(p *Persisted) {
	if p == nil {
		return
	}
	r := e.opt.Clock.Now()
	e.mu.Lock()
	e.agenda = p.Agenda
	if e.agenda != nil {
		agenda.SortSlots(e.agenda.Slots)
	}
	e.revision = p.Revision
	if p.Runtime != nil {
		e.rt = p.Runtime
		if e.rt.History == nil {
			e.rt.History = map[string]*SlotRun{}
		}
	}
	e.changes = p.Changes
	e.opt.Clock.SetOffset(time.Duration(p.RehearsalOffsetSeconds) * time.Second)
	r = e.opt.Clock.Now()
	if e.rt.Armed && !e.opt.Clock.Valid() {
		e.rt.Armed = false
		e.rt.DisarmReason = "clock_invalid_at_boot"
		e.noticeLocked(r.Agenda, "clock_invalid", "error", "The device clock looked invalid after restart, so the show was disarmed. Check time sync, then arm again.")
	} else if e.rt.Armed {
		if h := e.rt.Hold; h != nil {
			h.Recovered = true
			name := "the idle gap"
			if s, ok := e.slotLocked(h.SlotID); ok {
				name = s.Label()
			}
			e.noticeLocked(r.Agenda, "hold_recovered", "warning", "Recovered after restart: Hold is still on for "+name+".")
		}
		before := e.statusDigestLocked()
		res := e.stateLocked().evaluate(r.Agenda, causeRecovery)
		if res.changed && before != e.statusDigestLocked() {
			e.noticeLocked(r.Agenda, "recovered", "info", "Recovered after restart; the schedule was re-evaluated at the current time. Missed cues were not played.")
		}
		e.persistLocked(r.Agenda)
	}
	e.viewKey = e.viewKeyLocked(r.Agenda)
	snap := e.snapshotLocked(r)
	e.mu.Unlock()
	e.publish(snap)
}

// Subscribe registers a snapshot listener (called after every change).
func (e *Engine) Subscribe(fn func(*Snapshot)) {
	e.subMu.Lock()
	defer e.subMu.Unlock()
	e.subs = append(e.subs, fn)
}

// SubscribeCues registers a cue listener.
func (e *Engine) SubscribeCues(fn func(CueEvent)) {
	e.subMu.Lock()
	defer e.subMu.Unlock()
	e.cueSubs = append(e.cueSubs, fn)
}

func (e *Engine) publish(s *Snapshot) {
	if s == nil {
		return
	}
	e.subMu.Lock()
	subs := append([]func(*Snapshot){}, e.subs...)
	e.subMu.Unlock()
	for _, fn := range subs {
		fn(s)
	}
}

func (e *Engine) emitCues(cues []CueEvent) {
	if len(cues) == 0 {
		return
	}
	e.subMu.Lock()
	subs := append([]func(CueEvent){}, e.cueSubs...)
	e.subMu.Unlock()
	for _, c := range cues {
		for _, fn := range subs {
			fn(c)
		}
	}
}

// syncLocked brings the runtime up to date with reading r. It returns a
// snapshot to publish when something changed, plus any cues that fired.
func (e *Engine) syncLocked(r clock.Reading) (*Snapshot, []CueEvent) {
	c := causeTick
	if r.Correction != nil {
		c = causeCorrection
		e.noticeLocked(r.Agenda, "clock_corrected", "warning",
			fmt.Sprintf("Device clock was corrected by %s. Countdowns follow the corrected time; cues crossed by the jump were not played.", agenda.FormatDelta(r.Correction.Delta.Round(time.Second))))
		e.opt.Logf("clock: correction %v", r.Correction.Delta)
	}
	e.prunePreviewsLocked(r.Wall)
	res := e.stateLocked().evaluate(r.Agenda, c)
	// Also publish when something clients show changes with time alone: a held
	// slot passing its deadline, the countdown level, or the minutes an early
	// Next would gain. (Only publish paths update viewKey; plain reads do not.)
	key := e.viewKeyLocked(r.Agenda)
	if res.changed || r.Correction != nil {
		e.persistLocked(r.Agenda)
		e.viewKey = key
		return e.snapshotLocked(r), res.cues
	}
	if key != e.viewKey {
		e.viewKey = key
		return e.snapshotLocked(r), res.cues
	}
	return nil, res.cues
}

func (e *Engine) viewKeyLocked(now time.Time) string {
	if e.agenda == nil || !e.rt.Armed {
		return ""
	}
	key := "idle"
	if cur := e.rt.Current; cur != nil {
		if s, ok := e.slotLocked(cur.SlotID); ok {
			rem := s.End.Sub(now)
			key = fmt.Sprintf("%s|%v|%s", s.ID, rem <= 0, e.opt.Config.Get().Cues.LevelFor(rem))
		}
	}
	if t, ok := e.stateLocked().nextTarget(); ok && t.Start.After(now) {
		key += fmt.Sprintf("|%d", int(t.Start.Sub(now)/time.Minute))
	}
	return key
}

// do runs fn under the lock after syncing the runtime, then publishes the
// newest snapshot and all cues outside the lock. fn returns the snapshot of
// its own commit (or nil) and its cues.
func (e *Engine) do(fn func(r clock.Reading) (*Snapshot, []CueEvent)) {
	r := e.opt.Clock.Now()
	e.mu.Lock()
	psnap, pcues := e.syncLocked(r)
	snap, cues := fn(r)
	e.mu.Unlock()
	if snap == nil {
		snap = psnap
	}
	e.publish(snap)
	e.emitCues(append(pcues, cues...))
}

// Tick evaluates the runtime at the current time. Call it a few times a second.
func (e *Engine) Tick() {
	e.do(func(clock.Reading) (*Snapshot, []CueEvent) { return nil, nil })
}

// Run ticks until stop is closed.
func (e *Engine) Run(stop <-chan struct{}, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			e.Tick()
		}
	}
}

// Snapshot returns the current state.
func (e *Engine) Snapshot() *Snapshot {
	r := e.opt.Clock.Now()
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.snapshotLocked(r)
}

// Persisted returns a copy of the persisted form (for diagnostics/export).
func (e *Engine) Persisted() *Persisted {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.persistedLocked(time.Now())
}

func (e *Engine) stateLocked() *evalState {
	var slots []agenda.Slot
	if e.agenda != nil {
		slots = e.agenda.Slots
	}
	return &evalState{slots: slots, rt: e.rt, cues: e.opt.Config.Get().Cues}
}

// Slot returns a copy of a slot by ID.
func (e *Engine) Slot(id string) (agenda.Slot, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.slotLocked(id)
}

func (e *Engine) slotLocked(id string) (agenda.Slot, bool) {
	if e.agenda == nil || id == "" {
		return agenda.Slot{}, false
	}
	i := agenda.Find(e.agenda.Slots, id)
	if i < 0 {
		return agenda.Slot{}, false
	}
	return e.agenda.Slots[i], true
}

func (e *Engine) locLocked() *time.Location { return e.agenda.Location() }

func (e *Engine) statusDigestLocked() string {
	var b strings.Builder
	if e.rt.Current != nil {
		b.WriteString(e.rt.Current.SlotID)
	}
	ids := make([]string, 0, len(e.rt.History))
	for id, run := range e.rt.History {
		ids = append(ids, id+"="+run.Status)
	}
	sort.Strings(ids)
	b.WriteString(strings.Join(ids, ","))
	return b.String()
}

func (e *Engine) persistedLocked(now time.Time) *Persisted {
	changes := make([]*ChangeRecord, len(e.changes))
	copy(changes, e.changes)
	return &Persisted{
		DataVersion:            PersistVersion,
		SavedAt:                now,
		Agenda:                 e.agenda.Clone(),
		Revision:               e.revision,
		Runtime:                e.rt.clone(),
		Changes:                changes,
		RehearsalOffsetSeconds: int64(e.opt.Clock.Offset() / time.Second),
	}
}

// persistLocked writes state durably before a change is acknowledged. A
// storage failure is surfaced but never stops the live show.
func (e *Engine) persistLocked(now time.Time) {
	if err := e.opt.Persist(e.persistedLocked(now)); err != nil {
		if e.storeErr == "" {
			e.noticeLocked(now, "storage_failed", "error", "Saving state failed; changes are live but would be lost on restart: "+err.Error())
		}
		e.storeErr = err.Error()
		e.opt.Logf("store: %v", err)
		return
	}
	e.storeErr = ""
}

func (e *Engine) noticeLocked(at time.Time, code, severity, msg string) {
	e.notices = append(e.notices, Notice{At: at, Code: code, Severity: severity, Message: msg})
	if len(e.notices) > maxNotices {
		e.notices = e.notices[len(e.notices)-maxNotices:]
	}
}

func (e *Engine) auditLocked(a Actor, op, reqID string, slotIDs []string, summary string, at time.Time) {
	e.opt.Audit(AuditRecord{At: at, Actor: a.Name(), Role: a.Role.String(), Origin: a.Origin, Client: a.Client,
		Op: op, RequestID: reqID, Revision: e.revision, SlotIDs: slotIDs, Summary: summary})
	e.opt.Logf("audit: %s by %s/%s (%s) rev=%d: %s", op, a.Name(), a.Origin, a.Role, e.revision, summary)
}

// commitLocked finishes a mutating command: bring the runtime up to date,
// persist, and build the snapshot to publish after unlocking.
func (e *Engine) commitLocked(r clock.Reading, c cause) (*Snapshot, []CueEvent) {
	res := e.stateLocked().evaluate(r.Agenda, c)
	e.persistLocked(r.Agenda)
	e.viewKey = e.viewKeyLocked(r.Agenda)
	return e.snapshotLocked(r), res.cues
}
