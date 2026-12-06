// Package clock provides the agenda clock: host wall time used for agenda
// arithmetic, with host clock corrections detected against a monotonic source.
//
// Agenda times are wall-clock instants, so the agenda clock follows the host
// wall clock. The monotonic reading is used only to notice when the wall clock
// was stepped (NTP correction, manual change) so the engine can handle the step
// explicitly: no backlog of cues, a logged event, and a published warning.
package clock

import (
	"sync"
	"time"
)

// Source abstracts the host clock so tests can step wall time independently of
// monotonic time.
type Source interface {
	// Wall returns the current wall-clock time without a monotonic reading.
	Wall() time.Time
	// Mono returns monotonic elapsed time. It never goes backwards.
	Mono() time.Duration
}

// System is the real host clock.
type System struct{ start time.Time }

// NewSystem returns a Source backed by the host clock.
func NewSystem() *System { return &System{start: time.Now()} }

// Wall implements Source.
func (s *System) Wall() time.Time { return time.Now().Round(0) }

// Mono implements Source.
func (s *System) Mono() time.Duration { return time.Since(s.start) }

// Fake is a manually driven Source for tests and simulations.
type Fake struct {
	mu   sync.Mutex
	wall time.Time
	mono time.Duration
}

// NewFake returns a fake clock whose wall time starts at t.
func NewFake(t time.Time) *Fake { return &Fake{wall: t.Round(0)} }

// Wall implements Source.
func (f *Fake) Wall() time.Time { f.mu.Lock(); defer f.mu.Unlock(); return f.wall }

// Mono implements Source.
func (f *Fake) Mono() time.Duration { f.mu.Lock(); defer f.mu.Unlock(); return f.mono }

// Advance moves wall and monotonic time forward together (normal passage of time).
func (f *Fake) Advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.wall = f.wall.Add(d)
	f.mono += d
}

// StepWall changes only the wall clock, simulating an NTP step or manual change.
func (f *Fake) StepWall(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.wall = f.wall.Add(d)
}

// Correction describes a detected step of the host wall clock.
type Correction struct {
	// Delta is how far the wall clock moved beyond (positive) or behind
	// (negative) what monotonic time predicted.
	Delta time.Duration `json:"deltaMs"`
	// At is the agenda time after the step.
	At time.Time `json:"at"`
}

// Reading is one observation of the agenda clock.
type Reading struct {
	// Agenda is the time used for all agenda arithmetic (wall + rehearsal offset).
	Agenda time.Time
	// Wall is the host wall-clock time.
	Wall time.Time
	// Correction is non-nil when a wall-clock step was detected since the
	// previous reading.
	Correction *Correction
}

// MinValidYear is the earliest year the host clock is considered plausible.
const MinValidYear = 2026

// AgendaClock is safe for concurrent use.
type AgendaClock struct {
	mu        sync.Mutex
	src       Source
	threshold time.Duration
	offset    time.Duration
	haveLast  bool
	lastWall  time.Time
	lastMono  time.Duration
	lastCorr  *Correction
}

// NewAgendaClock returns an agenda clock over src. Steps larger than threshold
// are reported as corrections; smaller adjustments pass through silently.
func NewAgendaClock(src Source, threshold time.Duration) *AgendaClock {
	if threshold <= 0 {
		threshold = 2 * time.Second
	}
	return &AgendaClock{src: src, threshold: threshold}
}

// Now reads the clock.
func (c *AgendaClock) Now() Reading {
	c.mu.Lock()
	defer c.mu.Unlock()
	wall := c.src.Wall()
	mono := c.src.Mono()
	var corr *Correction
	if c.haveLast {
		expected := c.lastWall.Add(mono - c.lastMono)
		delta := wall.Sub(expected)
		if delta > c.threshold || delta < -c.threshold {
			corr = &Correction{Delta: delta, At: wall.Add(c.offset)}
			c.lastCorr = corr
		}
	}
	c.haveLast = true
	c.lastWall = wall
	c.lastMono = mono
	return Reading{Agenda: wall.Add(c.offset), Wall: wall, Correction: corr}
}

// Valid reports whether the host clock looks plausible.
func (c *AgendaClock) Valid() bool {
	return c.src.Wall().Year() >= MinValidYear
}

// Offset returns the rehearsal offset.
func (c *AgendaClock) Offset() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.offset
}

// SetOffset sets the rehearsal offset (agenda time = wall time + offset).
// Changing it is reported to the engine by the caller, not as a correction.
func (c *AgendaClock) SetOffset(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.offset = d
}

// LastCorrection returns the most recent detected correction, if any.
func (c *AgendaClock) LastCorrection() *Correction {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastCorr
}
