package presenter

import (
	"testing"
	"time"

	"c17timer/internal/config"
	"c17timer/internal/engine"
)

var chi, _ = time.LoadLocation("America/Chicago")

func at(h, m, s int) time.Time { return time.Date(2027, 1, 19, h, m, s, 0, chi) }

func snap(state string, cur *engine.CurrentView, next *engine.SlotRef) *engine.Snapshot {
	return &engine.Snapshot{
		Agenda: &engine.AgendaView{TimeZone: "America/Chicago", Slots: []engine.SlotView{
			{ID: "talk", Type: "talk"}, {ID: "brk", Type: "break"},
		}},
		Runtime: engine.RuntimeView{Armed: true, State: state, Current: cur, Next: next},
	}
}

func TestCountdownText(t *testing.T) {
	cues := config.Defaults().Cues
	cases := []struct {
		d    time.Duration
		mode string
		want string
	}{
		{61 * time.Second, "seconds", "01:01"},
		{400 * time.Millisecond, "seconds", "00:01"},
		{time.Hour, "seconds", "1:00:00"},
		{time.Hour + 59*time.Second + 500*time.Millisecond, "seconds", "1:01:00"},
		{61 * time.Second, "minutes", "2 MIN"},
		{290 * time.Second, "cues", "5 MIN LEFT"},
		{45 * time.Second, "cues", "1 MIN LEFT"},
		{700 * time.Second, "cues", ""},
	}
	for _, c := range cases {
		if got := countdownText(c.d, c.mode, cues); got != c.want {
			t.Errorf("%v %s: got %q want %q", c.d, c.mode, got, c.want)
		}
	}
}

func TestRenderLevelsAndStates(t *testing.T) {
	cfg := config.Defaults()
	cur := &engine.CurrentView{SlotID: "talk", Type: "talk", Deadline: at(9, 0, 0), Countdown: true}
	if f := Render(&engine.Snapshot{Runtime: engine.RuntimeView{Armed: false}}, at(8, 0, 0), cfg); f.DisplayOn || f.Kind != "disarmed" {
		t.Fatalf("disarmed must not drive the display: %+v", f)
	}
	f := Render(snap(engine.StateActive, cur, nil), at(8, 30, 0), cfg)
	if f.Text != "30:00" || f.Level != config.LevelNormal || f.Light != config.LevelNormal || f.Background != "#000000" {
		t.Fatalf("normal: %+v", f)
	}
	f = Render(snap(engine.StateActive, cur, nil), at(8, 56, 0), cfg)
	if f.Text != "04:00" || f.Level != config.LevelWarning || f.Background != "#FFB000" || f.TextColor != "#000000" {
		t.Fatalf("warning: %+v", f)
	}
	f = Render(snap(engine.StateOvertime, cur, nil), at(9, 0, 5), cfg)
	if f.Text != "TIME" || f.Level != config.LevelTime || f.Background != "#C8102E" || f.Light != config.LevelTime {
		t.Fatalf("overtime: %+v", f)
	}
	cfg.Display.ColorsEnabled = false
	if f = Render(snap(engine.StateOvertime, cur, nil), at(9, 0, 5), cfg); f.Background != "#000000" || f.Text != "TIME" {
		t.Fatalf("text-only fallback must keep TIME without colour: %+v", f)
	}
}

func TestRenderBreakGapAndLinger(t *testing.T) {
	cfg := config.Defaults()
	brk := &engine.CurrentView{SlotID: "brk", Type: "break", Deadline: at(10, 15, 0), Countdown: false}
	if f := Render(snap(engine.StateActive, brk, nil), at(10, 5, 0), cfg); f.Text != "BREAK UNTIL 10:15" || f.Light != "" {
		t.Fatalf("break: %+v", f)
	}
	next := &engine.SlotRef{SlotID: "x", Start: at(14, 30, 0)}
	if f := Render(snap(engine.StateGap, nil, next), at(14, 20, 0), cfg); f.Text != "NEXT 14:30" || f.Light != "" {
		t.Fatalf("gap: %+v", f)
	}
	s := snap(engine.StateGap, nil, next)
	s.Runtime.LastEnded = &engine.Ended{SlotID: "talk", At: at(14, 15, 0), Reason: "deadline"}
	if f := Render(s, at(14, 15, 10), cfg); f.Text != "TIME" {
		t.Fatalf("TIME should linger after a slot ends into a gap: %+v", f)
	}
	if f := Render(s, at(14, 16, 0), cfg); f.Text != "NEXT 14:30" {
		t.Fatalf("linger must end: %+v", f)
	}
	s.Runtime.LastEnded.Reason = "edited" // the moderator dragged the slot into the past
	if f := Render(s, at(14, 15, 1), cfg); f.Text != "NEXT 14:30" || f.Light != "" {
		t.Fatalf("an edit that ended the slot must not linger on TIME: %+v", f)
	}
}

func TestRenderNextOnlyWhenTheNextSlotIsToday(t *testing.T) {
	cfg := config.Defaults()
	tomorrow := &engine.SlotRef{SlotID: "x", Start: at(8, 30, 0).AddDate(0, 0, 1)}
	for _, state := range []string{engine.StateBeforeStart, engine.StateGap, engine.StateIdleHold} {
		if f := Render(snap(state, nil, tomorrow), at(20, 0, 0), cfg); f.DisplayOn || f.Text != "" || f.Light != "" {
			t.Fatalf("%s: a next slot on another day must leave the device's idle screen: %+v", state, f)
		}
	}
	if f := Render(snap(engine.StateBeforeStart, nil, tomorrow), at(0, 5, 0).AddDate(0, 0, 1), cfg); f.Text != "NEXT 08:30" {
		t.Fatalf("after midnight the slot is today and NEXT shows: %+v", f)
	}
	// The day is the agenda's: 17:30 and 18:30 in Chicago (UTC-6 in January)
	// are on different UTC dates but the same local date.
	next := &engine.SlotRef{SlotID: "y", Start: at(18, 30, 0)}
	if f := Render(snap(engine.StateGap, nil, next), at(17, 30, 0), cfg); f.Text != "NEXT 18:30" {
		t.Fatalf("same local day across a UTC date change: %+v", f)
	}
	// A slot that runs out into a next-day gap still lingers on TIME.
	s := snap(engine.StateGap, nil, tomorrow)
	s.Runtime.LastEnded = &engine.Ended{SlotID: "talk", At: at(17, 0, 0), Reason: "deadline"}
	if f := Render(s, at(17, 0, 5), cfg); f.Text != "TIME" {
		t.Fatalf("TIME linger must not depend on the next slot's day: %+v", f)
	}
	if f := Render(s, at(17, 1, 0), cfg); f.DisplayOn || f.Text != "" {
		t.Fatalf("after the linger the display clears: %+v", f)
	}
}
