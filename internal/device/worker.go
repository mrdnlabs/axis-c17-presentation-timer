package device

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"c17timer/internal/clock"
	"c17timer/internal/config"
	"c17timer/internal/engine"
	"c17timer/internal/presenter"
	"c17timer/internal/vapix"
)

// Channels.
const (
	ChanDisplay = "display"
	ChanLight   = "light"
	ChanAudio   = "audio"
)

type displayJob struct {
	stop  bool
	frame presenter.Frame
}

type cueJob struct {
	cue      engine.CueEvent
	received time.Time
}

// Worker turns snapshots into device calls. One goroutine per channel, so a
// slow call never delays the others; frames are latest-wins and cues older
// than 2 s are dropped (no stale backlog).
//
// Concurrency: every field below mu is guarded by mu. The step loop, the
// channel loops (display, light, audio, brightness) and HTTP handlers
// (TestOutput, State) all take mu; no device I/O happens while holding it.
type Worker struct {
	dev   Device
	cfg   *config.Store
	clock *clock.AgendaClock
	logf  func(string, ...any)

	mu            sync.Mutex
	snap          *engine.Snapshot
	health        map[string]*Health
	state         OutputState
	onState       func(OutputState)
	lastPub       time.Time
	caps          *Capabilities
	testUntil     map[string]time.Time
	cleanup       bool // a previous run may have left output on: clear it at start
	queuedDisplay *displayJob
	displayFailed bool
	displayTry    time.Time
	lastShownAt   time.Time
	queuedLight   *string // lightKey of what was last sent to the light loop
	lightFailed   bool
	lightTry      time.Time
	queuedBright  *config.DisplayBrightness
	brightFailed  bool
	brightTry     time.Time

	displayBox chan displayJob
	lightBox   chan string
	brightBox  chan config.DisplayBrightness
	audioQ     chan cueJob
}

// NewWorker returns a worker for dev.
func NewWorker(dev Device, cfg *config.Store, ac *clock.AgendaClock, logf func(string, ...any)) *Worker {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	w := &Worker{dev: dev, cfg: cfg, clock: ac, logf: logf,
		health:     map[string]*Health{ChanDisplay: {Status: "unknown"}, ChanLight: {Status: "unknown"}, ChanAudio: {Status: "unknown"}},
		testUntil:  map[string]time.Time{},
		displayBox: make(chan displayJob, 1), lightBox: make(chan string, 1), brightBox: make(chan config.DisplayBrightness, 1), audioQ: make(chan cueJob, 4)}
	w.state.Device = dev.Kind()
	return w
}

// CleanupOnStart makes the worker clear the display and LED at start even if
// nothing needs showing (use after a crash while armed).
func (w *Worker) CleanupOnStart() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.cleanup = true
}

// OnState registers a listener for output-state changes (throttled to 1/s).
func (w *Worker) OnState(fn func(OutputState)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.onState = fn
}

// SetSnapshot gives the worker the latest engine state.
func (w *Worker) SetSnapshot(s *engine.Snapshot) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.snap == nil || s.Seq > w.snap.Seq {
		w.snap = s
	}
}

// Cue queues a cue, dropping the oldest when the queue is full.
func (w *Worker) Cue(c engine.CueEvent) {
	job := cueJob{cue: c, received: time.Now()}
	for i := 0; i < 2; i++ {
		select {
		case w.audioQ <- job:
			return
		default:
			select {
			case <-w.audioQ:
			default:
			}
		}
	}
}

// State returns the current output state.
func (w *Worker) State() OutputState {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.stateLocked()
}

func (w *Worker) stateLocked() OutputState {
	s := w.state
	s.Health = map[string]Health{}
	for k, v := range w.health {
		s.Health[k] = *v
	}
	return s
}

// Capabilities returns the last probe result (probing once if needed).
func (w *Worker) Capabilities(ctx context.Context, refresh bool) Capabilities {
	w.mu.Lock()
	c := w.caps
	w.mu.Unlock()
	if c != nil && !refresh {
		return *c
	}
	probed := w.dev.Probe(ctx, w.cfg.Get().Light)
	w.mu.Lock()
	w.caps = &probed
	w.mu.Unlock()
	return probed
}

// TimeSync reports the device's NTP state.
func (w *Worker) TimeSync(ctx context.Context) (vapix.TimeSync, error) { return w.dev.TimeSync(ctx) }

// Run drives the device until ctx is cancelled, then releases the outputs.
func (w *Worker) Run(ctx context.Context) {
	var wg sync.WaitGroup
	wg.Add(4)
	go func() { defer wg.Done(); w.displayLoop(ctx) }()
	go func() { defer wg.Done(); w.lightLoop(ctx) }()
	go func() { defer wg.Done(); w.audioLoop(ctx) }()
	go func() { defer wg.Done(); w.brightnessLoop(ctx) }()
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			wg.Wait()
			w.release()
			return
		case <-t.C:
			w.step()
		}
	}
}

func (w *Worker) release() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	w.mu.Lock()
	shown, lit := w.state.Shown != nil, w.state.Light != ""
	w.mu.Unlock()
	if shown {
		_ = w.dev.StopText(ctx)
	}
	if lit {
		_ = w.dev.StopLight(ctx)
	}
}

func backoff(failures int) time.Duration {
	d := time.Second << min(failures, 4)
	if d > 10*time.Second {
		d = 10 * time.Second
	}
	return d
}

func (w *Worker) step() {
	cfg := w.cfg.Get()
	now := w.clock.Now().Agenda
	wall := time.Now()
	w.mu.Lock()
	defer w.mu.Unlock()
	frame := presenter.Render(w.snap, now, cfg)
	w.state.Frame = frame

	if !wall.Before(w.testUntil[ChanDisplay]) {
		stop := !frame.DisplayOn || !cfg.Display.Enabled
		job := displayJob{stop: stop}
		if !stop {
			job.frame = frame
		}
		q := w.queuedDisplay
		var due bool
		switch {
		case q == nil:
			due = !stop || w.cleanup || w.state.Shown != nil
		case stop != q.stop || (!stop && !frame.Same(q.frame)):
			due = true
		case w.displayFailed && wall.Sub(w.displayTry) > backoff(w.health[ChanDisplay].ConsecutiveFailures):
			due = true // retry the same frame
		case !stop && cfg.Display.ExpiryMs > 0 && wall.Sub(w.lastShownAt) > time.Duration(cfg.Display.ExpiryMs/3)*time.Millisecond:
			due = true // refresh before the notification expires
		}
		if due {
			w.queuedDisplay, w.displayTry = &job, wall
			replace(w.displayBox, job)
		}
	}
	if !wall.Before(w.testUntil[ChanLight]) {
		level := frame.Light
		if !cfg.Light.Enabled {
			level = ""
		}
		key := lightKey(level, cfg.Light)
		q := w.queuedLight
		var due bool
		switch {
		case q == nil:
			due = level != "" || w.cleanup || w.state.Light != ""
		case *q != key: // a new level, or saved settings (e.g. brightness) for this one
			due = true
		case w.lightFailed && wall.Sub(w.lightTry) > backoff(w.health[ChanLight].ConsecutiveFailures):
			due = true
		}
		if due {
			w.queuedLight, w.lightTry = &key, wall
			replace(w.lightBox, level)
		}
	}
	if b := cfg.Display.Brightness; b.Mode == config.BrightnessAdaptive || b.Mode == config.BrightnessFixed {
		if b.Mode == config.BrightnessAdaptive {
			b.Level = 0 // the level does not matter while adaptive
		}
		if q := w.queuedBright; q == nil || *q != b || (w.brightFailed && wall.Sub(w.brightTry) > time.Minute) {
			w.queuedBright, w.brightTry = &b, wall
			replace(w.brightBox, b)
		}
	} else {
		w.queuedBright, w.state.BrightnessError = nil, "" // "device": left as set on the device
	}
	w.cleanup = false
	w.setDisabledLocked(cfg)
	w.publishLocked(false)
}

func (w *Worker) setDisabledLocked(cfg config.Config) {
	set := func(ch string, enabled bool, why string) {
		h := w.health[ch]
		if !enabled {
			h.Status, h.Detail = "disabled", why
		} else if h.Status == "disabled" {
			h.Status, h.Detail = "unknown", ""
		}
	}
	set(ChanDisplay, cfg.Display.Enabled, "display output turned off in settings")
	set(ChanLight, cfg.Light.Enabled, "light output turned off in settings")
	set(ChanAudio, cfg.Audio.Enabled, "audio output turned off in settings")
}

func replace[T any](box chan T, v T) {
	select {
	case <-box:
	default:
	}
	select {
	case box <- v:
	default:
	}
}

func (w *Worker) record(ch string, err error, latency time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.recordLocked(ch, err, latency)
}

func (w *Worker) recordLocked(ch string, err error, latency time.Duration) {
	h := w.health[ch]
	now := time.Now()
	h.LastLatencyMs = latency.Milliseconds()
	h.Sent++
	if err == nil {
		h.ConsecutiveFailures, h.LastOK = 0, &now
		if h.Status != "disabled" {
			h.Status, h.Detail = "ok", ""
		}
	} else {
		h.ConsecutiveFailures++
		h.LastError, h.LastErrorAt = err.Error(), &now
		if h.Status != "disabled" {
			h.Status = "degraded"
			if h.ConsecutiveFailures >= 3 {
				h.Status = "failed"
			}
		}
		w.logf("output %s: %v", ch, err)
	}
	w.publishLocked(true)
}

func (w *Worker) publishLocked(force bool) {
	w.state.Updated = time.Now()
	if w.onState == nil || (!force && time.Since(w.lastPub) < time.Second) {
		return
	}
	w.lastPub = time.Now()
	st, fn := w.stateLocked(), w.onState
	go fn(st)
}

func (w *Worker) displayLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-w.displayBox:
			expiry := w.cfg.Get().Display.ExpiryMs
			cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			start := time.Now()
			var err error
			if job.stop {
				err = w.dev.StopText(cctx)
			} else {
				err = w.dev.ShowText(cctx, job.frame, expiry)
			}
			cancel()
			if ctx.Err() != nil {
				return
			}
			w.mu.Lock()
			w.displayFailed = err != nil
			if err == nil {
				if job.stop {
					w.state.Shown = nil
				} else {
					f := job.frame
					w.state.Shown, w.lastShownAt = &f, time.Now()
				}
			}
			w.recordLocked(ChanDisplay, err, time.Since(start))
			w.mu.Unlock()
		}
	}
}

func (w *Worker) lightLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case level := <-w.lightBox:
			cfg := w.cfg.Get()
			cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			start := time.Now()
			var err error
			if level == "" {
				err = w.dev.StopLight(cctx)
			} else {
				err = w.dev.SetLight(cctx, level, cfg.Light.Levels[level], cfg.Light)
			}
			cancel()
			if ctx.Err() != nil {
				return
			}
			w.mu.Lock()
			w.lightFailed = err != nil
			if err == nil {
				w.state.Light = level
			}
			w.recordLocked(ChanLight, err, time.Since(start))
			w.mu.Unlock()
		}
	}
}

// lightKey identifies what the LED should show: the level plus its settings,
// so a saved change (e.g. brightness) shows at once while the level stays the same.
func lightKey(level string, lc config.LightConfig) string {
	if level == "" {
		return ""
	}
	return fmt.Sprintf("%s|%s|%d|%+v", level, lc.Function, lc.Priority, lc.Levels[level])
}

// brightnessLoop applies the display brightness setting (device-wide; not in
// "device" mode). Failures are retried each minute and shown in Setup.
func (w *Worker) brightnessLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case b := <-w.brightBox:
			adaptive := b.Mode == config.BrightnessAdaptive
			cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := w.dev.SetDisplayBrightness(cctx, adaptive, b.Level)
			cancel()
			if ctx.Err() != nil {
				return
			}
			w.mu.Lock()
			w.brightFailed = err != nil
			if err != nil {
				w.state.BrightnessError = "The display brightness was not applied: " + err.Error()
				w.logf("display brightness: %v", err)
			} else {
				w.state.BrightnessError = ""
				if w.caps != nil { // keep the reported brightness in step with the device
					c := *w.caps
					nb := vapix.DisplayBrightness{}
					if c.Display.Brightness != nil {
						nb = *c.Display.Brightness
					}
					nb.Adaptive = adaptive
					if !adaptive {
						nb.Manual = b.Level
					}
					c.Display.Brightness = &nb
					w.caps = &c
				}
			}
			w.publishLocked(true)
			w.mu.Unlock()
		}
	}
}

func (w *Worker) audioLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-w.audioQ:
			cfg := w.cfg.Get()
			rec := &CueRecord{At: job.received, Seconds: job.cue.Seconds, Clip: job.cue.Clip}
			var err error
			played := false
			start := time.Now()
			switch {
			case time.Since(job.received) > 2*time.Second:
				rec.Reason = "dropped: stale"
			case job.cue.Clip < 0:
				rec.Reason = "silent cue (no clip configured)"
			case job.cue.Muted:
				rec.Reason = "muted"
			case !cfg.Audio.Enabled:
				rec.Reason = "audio output off"
			default:
				cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
				err = w.dev.PlayClip(cctx, job.cue.Clip, cfg.Audio.Volume)
				cancel()
				played = true
				rec.Played = err == nil
				if err != nil {
					rec.Reason = err.Error()
				}
			}
			w.mu.Lock()
			w.state.LastCue = rec
			if played {
				w.recordLocked(ChanAudio, err, time.Since(start))
			} else {
				w.publishLocked(true)
			}
			w.mu.Unlock()
		}
	}
}

// TestOutput runs an explicit, labelled test on one channel for a few seconds.
// Display and light tests are refused while the show is armed.
func (w *Worker) TestOutput(ctx context.Context, channel, level string, clip int) error {
	cfg := w.cfg.Get()
	w.mu.Lock()
	armed := w.snap != nil && w.snap.Runtime.Armed
	if armed && channel != ChanAudio {
		w.mu.Unlock()
		return errors.New("disarm the show before testing the display or light")
	}
	until := time.Now().Add(6 * time.Second)
	switch channel {
	case ChanDisplay:
		w.testUntil[ChanDisplay], w.queuedDisplay, w.state.TestMode = until, nil, "display test"
		w.cleanup = true // re-sync the live state (incl. stop) when the test ends
	case ChanLight:
		if _, ok := cfg.Light.Levels[level]; !ok {
			w.mu.Unlock()
			return errors.New("unknown light level")
		}
		w.testUntil[ChanLight], w.queuedLight, w.state.TestMode = until, nil, "light test: "+level
		w.cleanup = true
	case ChanAudio:
		if clip < 0 {
			w.mu.Unlock()
			return errors.New("choose a clip")
		}
		w.state.TestMode = "audio test"
	default:
		w.mu.Unlock()
		return errors.New("channel must be display, light or audio")
	}
	w.mu.Unlock()

	start := time.Now()
	var err error
	switch channel {
	case ChanDisplay:
		f := presenter.Frame{DisplayOn: true, Text: "TEST " + time.Now().Format("15:04:05"), TextColor: "#FFFFFF", Background: "#5B2A86", TextSize: cfg.Display.TextSize}
		err = w.dev.ShowText(ctx, f, 5000)
	case ChanLight:
		err = w.dev.SetLight(ctx, level, cfg.Light.Levels[level], cfg.Light)
	case ChanAudio:
		err = w.dev.PlayClip(ctx, clip, cfg.Audio.Volume)
	}
	w.mu.Lock()
	w.recordLocked(channel, err, time.Since(start))
	w.mu.Unlock()
	time.AfterFunc(6*time.Second, func() {
		w.mu.Lock()
		w.state.TestMode = ""
		w.mu.Unlock()
	})
	return err
}
