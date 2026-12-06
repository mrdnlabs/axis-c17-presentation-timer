package engine

import (
	"time"

	"c17timer/internal/agenda"
	"c17timer/internal/config"
)

// cause tells evaluate why it runs; recovery and clock corrections never sound cues.
type cause int

const (
	causeTick cause = iota
	causeEdit
	causeCommand
	causeRecovery
	causeCorrection
)

// evalState is the data the state machine works on. It is a separate value so
// previews can simulate an edit on copies without touching the live engine.
type evalState struct {
	slots []agenda.Slot // sorted by start
	rt    *Runtime
	cues  config.CueConfig
}

type evalResult struct {
	changed bool
	cues    []CueEvent
}

func secs(n int) time.Duration { return time.Duration(n) * time.Second }

func (st *evalState) slot(id string) (agenda.Slot, bool) {
	i := agenda.Find(st.slots, id)
	if i < 0 {
		return agenda.Slot{}, false
	}
	return st.slots[i], true
}

// evaluate advances the runtime to now. See docs/architecture.md ADR-5/ADR-6.
func (st *evalState) evaluate(now time.Time, c cause) evalResult {
	var res evalResult
	if !st.rt.Armed {
		return res
	}
	silent := c == causeRecovery || c == causeCorrection
	var endedAtDeadline *agenda.Slot
	activatedNow := false

	for guard := 0; guard < 2*len(st.slots)+4; guard++ {
		if cur := st.rt.Current; cur != nil {
			s, ok := st.slot(cur.SlotID)
			if !ok {
				st.finish(now, "removed", StatusRemoved)
				res.changed = true
				continue
			}
			held := st.rt.Hold != nil && st.rt.Hold.SlotID == s.ID
			if !cur.Manual && !held && now.Before(s.Start) {
				// An edit moved this scheduled slot into the future: it is pending again.
				delete(st.rt.History, s.ID)
				st.rt.Current = nil
				res.changed = true
				continue
			}
			if now.Before(s.End) {
				if held && st.rt.Hold.Auto {
					st.rt.Hold = nil // an edit gave the overdue slot a future end
					res.changed = true
				}
				break
			}
			if held {
				break // overtime: presenter sees TIME until Release or Next
			}
			// Actual end is when it really ended (now: a tick at the deadline, a
			// release after a hold, an edit). After an outage or a clock step the
			// moment was not observed, so the scheduled deadline is recorded.
			end := now
			if silent {
				end = s.End
			}
			if end.Before(cur.Since) {
				end = cur.Since
			}
			if c == causeEdit {
				// The edit itself moved the deadline to now or earlier: the moderator
				// ended the slot, as with Next. No zero cue and no TIME linger; the
				// display goes straight to what follows.
				st.finish(end, "edited", StatusCompleted)
				res.changed = true
				continue
			}
			ended := s
			endedAtDeadline = &ended
			st.finish(end, "deadline", StatusCompleted)
			res.changed = true
			continue
		}
		if st.rt.Hold != nil {
			break // idle hold: no automatic start
		}
		for _, s := range st.slots {
			if !st.rt.done(s.ID) && !s.End.After(now) {
				st.mark(s.ID, StatusMissed, "missed")
				res.changed = true
			}
		}
		next := -1
		for i, s := range st.slots {
			if !st.rt.done(s.ID) && s.Contains(now) {
				next = i
				break
			}
		}
		if next < 0 {
			break
		}
		st.activate(st.slots[next], now, false)
		activatedNow = true
		res.changed = true
	}

	// Zero cue for a slot that ran out into a gap. At a deadline/handoff
	// collision the new slot wins and no zero cue is played.
	if endedAtDeadline != nil && !activatedNow && st.cues.ZeroCue && st.cues.AppliesTo(string(endedAtDeadline.Type)) && !silent {
		res.cues = append(res.cues, CueEvent{SlotID: endedAtDeadline.ID, Seconds: 0, Clip: st.cues.ZeroClip, Level: config.LevelTime, Muted: st.rt.Muted, At: now})
	}

	if cur := st.rt.Current; cur != nil {
		s, _ := st.slot(cur.SlotID)
		if st.cues.AppliesTo(string(s.Type)) {
			remaining := s.End.Sub(now)
			var crossed []config.Threshold
			for _, t := range st.cues.Thresholds { // sorted descending
				if remaining <= secs(t.Seconds) && !cur.fired(t.Seconds) {
					crossed = append(crossed, t)
				}
			}
			if len(crossed) > 0 {
				for _, t := range crossed {
					cur.Fired = append(cur.Fired, t.Seconds)
				}
				res.changed = true
				if !silent {
					// Several thresholds crossed in one step (an edit shortened the
					// slot): only the most urgent one sounds.
					t := crossed[len(crossed)-1]
					res.cues = append(res.cues, CueEvent{ActivationID: cur.ID, SlotID: s.ID, Seconds: t.Seconds, Clip: t.Clip, Level: t.Level, Muted: st.rt.Muted, At: now})
				}
			}
			if remaining <= 0 && !cur.ZeroFired && st.cues.ZeroCue {
				cur.ZeroFired = true
				res.changed = true
				if !silent {
					res.cues = append(res.cues, CueEvent{ActivationID: cur.ID, SlotID: s.ID, Seconds: 0, Clip: st.cues.ZeroClip, Level: config.LevelTime, Muted: st.rt.Muted, At: now})
				}
			}
		}
	}
	return res
}

// activate makes s the current slot. Cue thresholds the slot already starts
// below are marked fired silently (a 3-minute slot never plays the 5-minute cue).
func (st *evalState) activate(s agenda.Slot, now time.Time, manual bool) {
	a := &Activation{ID: agenda.NewID("act"), SlotID: s.ID, Since: now, Manual: manual}
	remaining := s.End.Sub(now)
	for _, t := range st.cues.Thresholds {
		if remaining <= secs(t.Seconds) {
			a.Fired = append(a.Fired, t.Seconds)
		}
	}
	if remaining <= 0 {
		a.ZeroFired = true
	}
	st.rt.Current = a
	t := now
	st.rt.History[s.ID] = &SlotRun{SlotID: s.ID, Status: StatusActive, ActualStart: &t, Manual: manual}
}

// finish ends the current activation.
func (st *evalState) finish(at time.Time, reason, status string) {
	cur := st.rt.Current
	if cur == nil {
		return
	}
	run := st.rt.History[cur.SlotID]
	if run == nil {
		since := cur.Since
		run = &SlotRun{SlotID: cur.SlotID, ActualStart: &since}
		st.rt.History[cur.SlotID] = run
	}
	t := at
	run.Status, run.ActualEnd, run.Reason = status, &t, reason
	st.rt.LastEnded = &Ended{SlotID: cur.SlotID, At: at, Reason: reason}
	if st.rt.Hold != nil && st.rt.Hold.SlotID == cur.SlotID {
		st.rt.Hold = nil
	}
	st.rt.Current = nil
}

func (st *evalState) mark(id, status, reason string) {
	st.rt.History[id] = &SlotRun{SlotID: id, Status: status, Reason: reason}
}

// nextTarget returns the slot Next would activate: the first uncompleted slot
// after the current one in schedule order (or the first uncompleted slot when
// nothing is current).
func (st *evalState) nextTarget() (agenda.Slot, bool) {
	after := -1
	if cur := st.rt.Current; cur != nil {
		after = agenda.Find(st.slots, cur.SlotID)
	}
	for i, s := range st.slots {
		if i <= after {
			continue
		}
		if !st.rt.done(s.ID) && (st.rt.Current == nil || s.ID != st.rt.Current.SlotID) {
			return s, true
		}
	}
	return agenda.Slot{}, false
}

// advance implements Next: complete the current slot, activate target now with
// its scheduled end. Slots between are marked missed. A target whose end has
// already passed is activated with an automatic hold so it shows TIME instead
// of being skipped instantly.
func (st *evalState) advance(now time.Time, target agenda.Slot) (skipped []string, overdue bool) {
	startIdx := 0
	if cur := st.rt.Current; cur != nil {
		startIdx = agenda.Find(st.slots, cur.SlotID) + 1
		st.finish(now, "next", StatusAdvanced)
	}
	st.rt.Hold = nil
	ti := agenda.Find(st.slots, target.ID)
	for i := startIdx; i >= 0 && i < ti; i++ {
		s := st.slots[i]
		if !st.rt.done(s.ID) {
			st.mark(s.ID, StatusMissed, "skipped")
			skipped = append(skipped, s.ID)
		}
	}
	st.activate(target, now, true)
	if !target.End.After(now) {
		st.rt.Hold = &Hold{SlotID: target.ID, Since: now, Auto: true}
		overdue = true
	}
	return skipped, overdue
}

// scheduledAt returns the slot the bare schedule says is running at t (ignores history).
func scheduledAt(slots []agenda.Slot, t time.Time) (agenda.Slot, bool) {
	for _, s := range slots {
		if s.Contains(t) {
			return s, true
		}
	}
	return agenda.Slot{}, false
}
