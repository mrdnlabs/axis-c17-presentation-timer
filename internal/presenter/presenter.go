// Package presenter turns engine state into what the presenter sees: the C17
// text frame and the LED level. It is pure so the same rules can be tested,
// simulated and shown in the moderator UI.
package presenter

import (
	"fmt"
	"math"
	"strings"
	"time"

	"c17timer/internal/config"
	"c17timer/internal/engine"
)

// Frame is the desired presenter output at one instant.
type Frame struct {
	// DisplayOn false means the app should not show anything (the device
	// returns to its own idle screen).
	DisplayOn  bool   `json:"display_on"`
	Text       string `json:"text,omitempty"`
	TextColor  string `json:"text_color,omitempty"`
	Background string `json:"background_color,omitempty"`
	TextSize   string `json:"text_size,omitempty"`
	// Level is normal|warning|final|time for countdowns, or break|gap|idle.
	Level string `json:"level"`
	// Light is the LED level: normal|warning|final|time, or "" for off.
	Light string `json:"light"`
	// Kind explains the frame: countdown, time, break, next, off, disarmed.
	Kind   string `json:"kind"`
	SlotID string `json:"slot_id,omitempty"`
}

// Same reports whether two frames would look identical on the device.
func (f Frame) Same(o Frame) bool {
	return f.DisplayOn == o.DisplayOn && f.Text == o.Text && f.TextColor == o.TextColor &&
		f.Background == o.Background && f.TextSize == o.TextSize
}

// Render computes the frame for the snapshot at agenda time now. The snapshot
// supplies deadlines; now supplies the second-by-second countdown.
func Render(s *engine.Snapshot, now time.Time, cfg config.Config) Frame {
	off := Frame{Kind: "off", Level: "idle"}
	if s == nil || s.Agenda == nil || !s.Runtime.Armed {
		off.Kind = "disarmed"
		return off
	}
	d := cfg.Display
	colors := func(level string) (string, string) {
		key := level
		if !d.ColorsEnabled {
			key = config.LevelNormal
		}
		c, ok := d.Colors[key]
		if !ok {
			c = config.ColorPair{Text: "#FFFFFF", Background: "#000000"}
		}
		return c.Text, c.Background
	}
	loc := time.UTC
	if l, err := time.LoadLocation(s.Agenda.TimeZone); err == nil {
		loc = l
	}
	rv := s.Runtime
	if c := rv.Current; c != nil {
		if !c.Countdown {
			if c.Type == "break" && d.ShowBreaks {
				tc, bg := colors("break")
				return Frame{DisplayOn: d.Enabled, Text: "BREAK UNTIL " + c.Deadline.In(loc).Format("15:04"), TextColor: tc, Background: bg,
					TextSize: "medium", Level: "break", Kind: "break", SlotID: c.SlotID}
			}
			return Frame{Kind: "off", Level: "idle", SlotID: c.SlotID}
		}
		remaining := c.Deadline.Sub(now)
		level := cfg.Cues.LevelFor(remaining)
		f := Frame{DisplayOn: d.Enabled, TextSize: d.TextSize, Level: level, Light: level, Kind: "countdown", SlotID: c.SlotID}
		if remaining <= 0 {
			f.Text, f.Kind = d.TimeText, "time"
		} else {
			f.Text = countdownText(remaining, d.Mode, cfg.Cues)
			if f.Text == "" {
				f.DisplayOn = false // "cues" mode above the first threshold
			}
		}
		f.TextColor, f.Background = colors(level)
		return f
	}
	if le := rv.LastEnded; le != nil && le.Reason == "deadline" && cfg.Cues.LingerSeconds > 0 {
		if since := now.Sub(le.At); since >= 0 && since < time.Duration(cfg.Cues.LingerSeconds)*time.Second && endedWithCountdown(s, le.SlotID, cfg) {
			tc, bg := colors(config.LevelTime)
			return Frame{DisplayOn: d.Enabled, Text: d.TimeText, TextColor: tc, Background: bg, TextSize: d.TextSize,
				Level: config.LevelTime, Light: config.LevelTime, Kind: "time", SlotID: le.SlotID}
		}
	}
	// "NEXT 08:30" carries no date, so it only shows when the next slot starts
	// today (in the agenda's zone). An agenda armed ahead of its day leaves the
	// device's own idle screen until that day.
	if (rv.State == engine.StateGap || rv.State == engine.StateIdleHold || rv.State == engine.StateBeforeStart) && d.ShowNextInGap && rv.Next != nil &&
		sameDay(rv.Next.Start, now, loc) {
		tc, bg := colors(config.LevelNormal)
		return Frame{DisplayOn: d.Enabled, Text: "NEXT " + rv.Next.Start.In(loc).Format("15:04"), TextColor: tc, Background: bg,
			TextSize: d.TextSize, Level: "gap", Kind: "next"}
	}
	return off
}

// sameDay reports whether a and b fall on the same calendar date in loc.
func sameDay(a, b time.Time, loc *time.Location) bool {
	ay, am, ad := a.In(loc).Date()
	by, bm, bd := b.In(loc).Date()
	return ay == by && am == bm && ad == bd
}

func endedWithCountdown(s *engine.Snapshot, id string, cfg config.Config) bool {
	for _, sl := range s.Agenda.Slots {
		if sl.ID == id {
			return cfg.Cues.AppliesTo(sl.Type)
		}
	}
	return false
}

// countdownText formats remaining time for the display mode. Seconds are
// rounded up, so "00:01" shows during the final second and TIME at zero.
func countdownText(remaining time.Duration, mode string, cues config.CueConfig) string {
	secs := int64(math.Ceil(remaining.Seconds()))
	switch mode {
	case "minutes":
		mins := (secs + 59) / 60
		return fmt.Sprintf("%d MIN", mins)
	case "cues":
		for i := len(cues.Thresholds) - 1; i >= 0; i-- { // ascending
			t := cues.Thresholds[i]
			if secs <= int64(t.Seconds) {
				return strings.ToUpper(fmt.Sprintf("%d MIN LEFT", (t.Seconds+59)/60))
			}
		}
		return ""
	}
	h, m, sec := secs/3600, (secs%3600)/60, secs%60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, sec)
	}
	return fmt.Sprintf("%02d:%02d", m, sec)
}
