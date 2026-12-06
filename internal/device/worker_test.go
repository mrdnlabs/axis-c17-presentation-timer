package device

import (
	"context"
	"testing"
	"time"

	"c17timer/internal/clock"
	"c17timer/internal/config"
	"c17timer/internal/engine"
)

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestWorkerDrivesOutputsAndReportsHealth(t *testing.T) {
	now := time.Now()
	ac := clock.NewAgendaClock(clock.NewFake(now), time.Hour)
	cfg := config.NewStore(config.Defaults(), nil)
	sim := NewSim()
	w := NewWorker(sim, cfg, ac, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()

	w.SetSnapshot(&engine.Snapshot{Seq: 1, Agenda: &engine.AgendaView{TimeZone: "UTC"},
		Runtime: engine.RuntimeView{Armed: true, State: engine.StateActive,
			Current: &engine.CurrentView{SlotID: "s", Type: "talk", Deadline: now.Add(90 * time.Second), Countdown: true}}})
	waitFor(t, "display text", func() bool { sim.mu.Lock(); defer sim.mu.Unlock(); return sim.Text != nil && sim.Text.Text == "01:30" })
	// 90 s left is inside the 5-minute threshold: warning level.
	waitFor(t, "light", func() bool { sim.mu.Lock(); defer sim.mu.Unlock(); return sim.Light == config.LevelWarning })
	if h := w.State().Health[ChanDisplay]; h.Status != "ok" {
		t.Fatalf("display health %+v", h)
	}

	// A muted cue is recorded but never played.
	w.Cue(engine.CueEvent{Seconds: 60, Clip: 3, Muted: true})
	waitFor(t, "muted cue record", func() bool { s := w.State(); return s.LastCue != nil && s.LastCue.Reason == "muted" })
	w.Cue(engine.CueEvent{Seconds: 60, Clip: 3})
	waitFor(t, "played cue", func() bool { sim.mu.Lock(); defer sim.mu.Unlock(); return len(sim.Clips) == 1 && sim.Clips[0] == 3 })

	// Failures are surfaced, then recovery is automatic (bounded retries).
	sim.FailNext(3)
	w.SetSnapshot(&engine.Snapshot{Seq: 2, Agenda: &engine.AgendaView{TimeZone: "UTC"},
		Runtime: engine.RuntimeView{Armed: true, State: engine.StateOvertime, Hold: &engine.Hold{SlotID: "s"},
			Current: &engine.CurrentView{SlotID: "s", Type: "talk", Deadline: now.Add(-time.Second), Countdown: true, Held: true}}})
	waitFor(t, "failure surfaced", func() bool { return w.State().Health[ChanDisplay].ConsecutiveFailures > 0 })
	waitFor(t, "recovered TIME", func() bool { sim.mu.Lock(); defer sim.mu.Unlock(); return sim.Text != nil && sim.Text.Text == "TIME" })

	// Disarming releases the display and the light.
	w.SetSnapshot(&engine.Snapshot{Seq: 3, Agenda: &engine.AgendaView{TimeZone: "UTC"}, Runtime: engine.RuntimeView{Armed: false}})
	waitFor(t, "released", func() bool { sim.mu.Lock(); defer sim.mu.Unlock(); return sim.Text == nil && sim.Light == "" })
	cancel()
	<-done
}

func TestWorkerAppliesBrightnessSettings(t *testing.T) {
	now := time.Now()
	ac := clock.NewAgendaClock(clock.NewFake(now), time.Hour)
	cfg := config.NewStore(config.Defaults(), nil)
	sim := NewSim()
	w := NewWorker(sim, cfg, ac, nil)
	w.Capabilities(context.Background(), true)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()
	update := func(fn func(c *config.Config)) {
		t.Helper()
		if _, err := cfg.Update(fn); err != nil {
			t.Fatal(err)
		}
	}
	simState := func(fn func()) { sim.mu.Lock(); defer sim.mu.Unlock(); fn() }

	// 90 s left: the warning level is lit at its configured brightness.
	w.SetSnapshot(&engine.Snapshot{Seq: 1, Agenda: &engine.AgendaView{TimeZone: "UTC"},
		Runtime: engine.RuntimeView{Armed: true, State: engine.StateActive,
			Current: &engine.CurrentView{SlotID: "s", Type: "talk", Deadline: now.Add(90 * time.Second), Countdown: true}}})
	waitFor(t, "warning light", func() (ok bool) {
		simState(func() { ok = sim.Light == config.LevelWarning && sim.LightLevel.Intensity == 2 })
		return
	})
	// "device" mode (the default) never writes the display brightness.
	time.Sleep(250 * time.Millisecond)
	simState(func() {
		if !sim.Brightness.Adaptive || sim.Brightness.Manual != 6 {
			t.Fatalf("device mode must leave the brightness alone: %+v", sim.Brightness)
		}
	})

	// A saved light brightness shows at once, though the level is unchanged.
	update(func(c *config.Config) {
		l := c.Light.Levels[config.LevelWarning]
		l.Intensity = 4
		c.Light.Levels[config.LevelWarning] = l
	})
	waitFor(t, "brighter warning light", func() (ok bool) {
		simState(func() { ok = sim.Light == config.LevelWarning && sim.LightLevel.Intensity == 4 })
		return
	})

	update(func(c *config.Config) {
		c.Display.Brightness = config.DisplayBrightness{Mode: config.BrightnessFixed, Level: 3}
	})
	waitFor(t, "fixed brightness", func() (ok bool) {
		simState(func() { ok = !sim.Brightness.Adaptive && sim.Brightness.Manual == 3 })
		return
	})
	if b := w.Capabilities(ctx, false).Display.Brightness; b == nil || b.Adaptive || b.Manual != 3 {
		t.Fatalf("reported brightness should follow what was applied: %+v", b)
	}
	update(func(c *config.Config) { c.Display.Brightness.Mode = config.BrightnessAdaptive })
	waitFor(t, "adaptive brightness", func() (ok bool) { simState(func() { ok = sim.Brightness.Adaptive }); return })

	cancel()
	<-done
}
