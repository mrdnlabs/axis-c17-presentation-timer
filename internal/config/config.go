// Package config holds the app's operator- and admin-editable settings with
// defaults and validation. Secrets are kept separately (see Secrets).
package config

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// DataVersion of the persisted config document.
const DataVersion = 1

// Visual levels used by cues, the display and the LED.
const (
	LevelNormal  = "normal"
	LevelWarning = "warning"
	LevelFinal   = "final"
	LevelTime    = "time"
)

// Config is the whole settings document.
type Config struct {
	DataVersion int           `json:"data_version"`
	Event       EventConfig   `json:"event"`
	Cues        CueConfig     `json:"cues"`
	Display     DisplayConfig `json:"display"`
	Light       LightConfig   `json:"light"`
	Audio       AudioConfig   `json:"audio"`
	Voice       VoiceConfig   `json:"voice"`
	Room        RoomConfig    `json:"room"`
}

// EventConfig holds import defaults.
type EventConfig struct {
	DefaultTimeZone string `json:"default_time_zone"`
}

// Threshold is one cue point counted back from a slot's deadline.
type Threshold struct {
	Seconds int    `json:"seconds"`
	Level   string `json:"level"`
	// Clip is the device media clip played at this threshold; -1 = silent.
	Clip int `json:"clip"`
}

// CueConfig controls countdown cues.
type CueConfig struct {
	Thresholds []Threshold `json:"thresholds"`
	ZeroCue    bool        `json:"zero_cue"`
	ZeroClip   int         `json:"zero_clip"`
	// Types lists slot types that receive cues and a presenter countdown.
	Types []string `json:"types"`
	// LingerSeconds keeps TIME on the presenter display after a slot runs out into
	// a gap (not when Next or an edit ended it).
	LingerSeconds int `json:"time_linger_seconds"`
}

// ColorPair is a text/background colour in #RRGGBB.
type ColorPair struct {
	Text       string `json:"text"`
	Background string `json:"background"`
}

// DisplayConfig controls the C17 text display.
type DisplayConfig struct {
	Enabled bool `json:"enabled"`
	// Mode: "seconds" (MM:SS), "minutes" ("12 MIN"), "cues" (only "5 MIN LEFT", "1 MIN LEFT", "TIME").
	Mode     string `json:"mode"`
	TextSize string `json:"text_size"`
	// ExpiryMs: 0 = notification stays until replaced; otherwise it expires after
	// this many ms unless refreshed (so a stopped app cannot leave stale digits).
	ExpiryMs int                  `json:"expiry_ms"`
	Colors   map[string]ColorPair `json:"colors"`
	// ColorsEnabled false = text-only fallback (white on black always).
	ColorsEnabled bool `json:"colors_enabled"`
	ShowBreaks    bool `json:"show_breaks"`
	// ShowNextInGap shows "NEXT 14:30" between slots instead of the device's
	// idle screen, when the next slot starts today.
	ShowNextInGap bool   `json:"show_next_in_gap"`
	TimeText      string `json:"time_text"`
	// Brightness is the display's own backlight, a device-wide setting.
	Brightness DisplayBrightness `json:"brightness"`
}

// Display brightness modes.
const (
	BrightnessDevice   = "device"   // leave it as set on the device (the app never writes it)
	BrightnessAdaptive = "adaptive" // the device follows the room light
	BrightnessFixed    = "fixed"    // hold Level
)

// DisplayBrightness is applied to the device whenever it changes (not in
// "device" mode). The C17 pauses adaptive brightness while a notification
// (the timer) is on screen, so a fixed level is steadier during a show.
type DisplayBrightness struct {
	Mode  string `json:"mode"`
	Level int    `json:"level"` // 1–7, used in "fixed" mode
}

// LightLevel describes the LED for one visual level.
type LightLevel struct {
	Off       bool   `json:"off"`
	Pattern   string `json:"pattern"`
	Color     string `json:"color"`
	Intensity int    `json:"intensity"`
	Speed     int    `json:"speed"`
}

// LightConfig controls the signalling LED.
type LightConfig struct {
	Enabled bool `json:"enabled"`
	// Function is the siren-and-light function name; "" selects a function
	// whose name contains "Signal" (never a strobe/siren by default).
	Function string                `json:"function"`
	Priority int                   `json:"priority"`
	Levels   map[string]LightLevel `json:"levels"`
}

// AudioConfig controls cue clips.
type AudioConfig struct {
	Enabled bool `json:"enabled"`
	// Volume 1..1000 (percent, linear) when the device supports it; 0 = device default.
	Volume int `json:"volume"`
}

// VoiceConfig controls the live voice assistant (provider key is a secret).
type VoiceConfig struct {
	Enabled      bool   `json:"enabled"`
	Provider     string `json:"provider"`
	Model        string `json:"model"`
	Voice        string `json:"voice"`
	Language     string `json:"language"`
	IdleSeconds  int    `json:"idle_seconds"`
	ShareNames   bool   `json:"share_presenter_names"`
	TokenMinutes int    `json:"token_minutes"`
}

// RoomConfig controls the projector view.
type RoomConfig struct {
	PublicEnabled  bool `json:"public_enabled"`
	ShowCountdown  bool `json:"show_countdown"`
	ShowPresenters bool `json:"show_presenters"`
	UpcomingCount  int  `json:"upcoming_count"`
}

// Defaults returns the shipped configuration.
func Defaults() Config {
	return Config{
		DataVersion: DataVersion,
		Event:       EventConfig{DefaultTimeZone: "America/Chicago"},
		Cues: CueConfig{
			Thresholds: []Threshold{
				{Seconds: 600, Level: LevelNormal, Clip: -1},
				{Seconds: 300, Level: LevelWarning, Clip: -1},
				{Seconds: 60, Level: LevelFinal, Clip: -1},
			},
			ZeroCue:       false,
			ZeroClip:      -1,
			Types:         []string{"talk", "qa", "other"},
			LingerSeconds: 30,
		},
		Display: DisplayConfig{
			Enabled:  true,
			Mode:     "seconds",
			TextSize: "large",
			// Spike (C1710, AXIS OS 12.11): a 3 s expiry refreshed at 1 Hz never
			// lapsed, and cleared ~2 s after refreshing stopped (crash safety).
			ExpiryMs: 3000,
			Colors: map[string]ColorPair{
				LevelNormal:  {Text: "#FFFFFF", Background: "#000000"},
				LevelWarning: {Text: "#000000", Background: "#FFB000"},
				LevelFinal:   {Text: "#000000", Background: "#FFB000"},
				LevelTime:    {Text: "#FFFFFF", Background: "#C8102E"},
				"break":      {Text: "#FFFFFF", Background: "#1F3A5F"},
			},
			ColorsEnabled: true,
			ShowBreaks:    true,
			ShowNextInGap: true,
			TimeText:      "TIME",
			Brightness:    DisplayBrightness{Mode: BrightnessDevice, Level: 4},
		},
		Light: LightConfig{
			Enabled:  true,
			Function: "",
			Priority: 5,
			Levels: map[string]LightLevel{
				// C1710 (AXIS OS 12.11) SignalingLED colours: red, green, blue,
				// yellow, purple, turquoise, white; no amber. Steady, no flashing.
				LevelNormal:  {Pattern: "Steady", Color: "green", Intensity: 1, Speed: 1},
				LevelWarning: {Pattern: "Steady", Color: "yellow", Intensity: 2, Speed: 1},
				LevelFinal:   {Pattern: "Steady", Color: "yellow", Intensity: 3, Speed: 1},
				LevelTime:    {Pattern: "Steady", Color: "red", Intensity: 3, Speed: 1},
			},
		},
		Audio: AudioConfig{Enabled: true, Volume: 0},
		Voice: VoiceConfig{
			Enabled:      false,
			Provider:     "gemini",
			Model:        "gemini-4-live",
			Voice:        "Kore",
			Language:     "en-US",
			IdleSeconds:  45,
			ShareNames:   true,
			TokenMinutes: 15,
		},
		Room: RoomConfig{PublicEnabled: false, ShowCountdown: false, ShowPresenters: true, UpcomingCount: 6},
	}
}

var (
	reColor = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)
	reName  = regexp.MustCompile(`^[A-Za-z0-9_.\-]{0,64}$`)
	reModel = regexp.MustCompile(`^[a-z0-9][a-z0-9.\-]{1,63}$`)
	reLang  = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{2,8})*$`)
)

// Normalize sorts thresholds and fills missing maps from defaults.
func (c *Config) Normalize() {
	d := Defaults()
	c.DataVersion = DataVersion
	sort.SliceStable(c.Cues.Thresholds, func(i, j int) bool { return c.Cues.Thresholds[i].Seconds > c.Cues.Thresholds[j].Seconds })
	if c.Display.Colors == nil {
		c.Display.Colors = d.Display.Colors
	}
	for k, v := range d.Display.Colors {
		if _, ok := c.Display.Colors[k]; !ok {
			c.Display.Colors[k] = v
		}
	}
	if c.Light.Levels == nil {
		c.Light.Levels = d.Light.Levels
	}
	for k, v := range d.Light.Levels {
		if _, ok := c.Light.Levels[k]; !ok {
			c.Light.Levels[k] = v
		}
	}
	if c.Display.TimeText == "" {
		c.Display.TimeText = d.Display.TimeText
	}
}

// Validate returns a list of human-readable problems; empty means valid.
func (c Config) Validate() []string {
	var p []string
	if _, err := time.LoadLocation(c.Event.DefaultTimeZone); err != nil || c.Event.DefaultTimeZone == "" || c.Event.DefaultTimeZone == "Local" {
		p = append(p, fmt.Sprintf("event.default_time_zone %q is not an IANA zone", c.Event.DefaultTimeZone))
	}
	if len(c.Cues.Thresholds) > 6 {
		p = append(p, "cues.thresholds: at most 6 thresholds")
	}
	seen := map[int]bool{}
	for _, t := range c.Cues.Thresholds {
		if t.Seconds < 10 || t.Seconds > 3*3600 {
			p = append(p, fmt.Sprintf("cues.thresholds: %d s is outside 10 s – 3 h", t.Seconds))
		}
		if seen[t.Seconds] {
			p = append(p, fmt.Sprintf("cues.thresholds: %d s appears twice", t.Seconds))
		}
		seen[t.Seconds] = true
		if t.Level != LevelNormal && t.Level != LevelWarning && t.Level != LevelFinal {
			p = append(p, fmt.Sprintf("cues.thresholds: level %q must be normal, warning or final", t.Level))
		}
		if t.Clip < -1 || t.Clip > 99 {
			p = append(p, "cues.thresholds: clip must be -1 (silent) or a media clip number 0–99")
		}
	}
	if c.Cues.ZeroClip < -1 || c.Cues.ZeroClip > 99 {
		p = append(p, "cues.zero_clip must be -1 or 0–99")
	}
	for _, t := range c.Cues.Types {
		switch t {
		case "talk", "break", "qa", "other":
		default:
			p = append(p, fmt.Sprintf("cues.types: unknown slot type %q", t))
		}
	}
	if c.Cues.LingerSeconds < 0 || c.Cues.LingerSeconds > 600 {
		p = append(p, "cues.time_linger_seconds must be 0–600")
	}
	switch c.Display.Mode {
	case "seconds", "minutes", "cues":
	default:
		p = append(p, "display.mode must be seconds, minutes or cues")
	}
	switch c.Display.TextSize {
	case "small", "medium", "large":
	default:
		p = append(p, "display.text_size must be small, medium or large")
	}
	if c.Display.ExpiryMs != 0 && (c.Display.ExpiryMs < 1500 || c.Display.ExpiryMs > 600000) {
		p = append(p, "display.expiry_ms must be 0 (until replaced) or 1500–600000")
	}
	for k, v := range c.Display.Colors {
		if !reColor.MatchString(v.Text) || !reColor.MatchString(v.Background) {
			p = append(p, fmt.Sprintf("display.colors.%s must use #RRGGBB", k))
		}
	}
	if t := strings.TrimSpace(c.Display.TimeText); t == "" || len(t) > 16 {
		p = append(p, "display.time_text must be 1–16 characters")
	}
	switch c.Display.Brightness.Mode {
	case BrightnessDevice, BrightnessAdaptive, BrightnessFixed:
	default:
		p = append(p, "display.brightness.mode must be device, adaptive or fixed")
	}
	if l := c.Display.Brightness.Level; l < 1 || l > 7 {
		p = append(p, "display.brightness.level must be 1–7")
	}
	if !reName.MatchString(c.Light.Function) {
		p = append(p, "light.function must be a function name (letters, digits, _ . -)")
	}
	if c.Light.Priority < 1 || c.Light.Priority > 13 {
		p = append(p, "light.priority must be 1–13")
	}
	for k, v := range c.Light.Levels {
		if v.Off {
			continue
		}
		if !reName.MatchString(v.Pattern) || v.Pattern == "" || !reName.MatchString(v.Color) || v.Color == "" {
			p = append(p, fmt.Sprintf("light.levels.%s needs a pattern and colour name", k))
		}
		if v.Intensity < 0 || v.Intensity > 5 || v.Speed < 0 || v.Speed > 5 {
			p = append(p, fmt.Sprintf("light.levels.%s: intensity 0–5, speed 0–5", k))
		}
	}
	if c.Audio.Volume < 0 || c.Audio.Volume > 1000 {
		p = append(p, "audio.volume must be 0–1000")
	}
	if c.Voice.Provider != "gemini" {
		p = append(p, "voice.provider must be gemini")
	}
	if !reModel.MatchString(c.Voice.Model) {
		p = append(p, "voice.model is not a valid model id")
	}
	if !reName.MatchString(c.Voice.Voice) || c.Voice.Voice == "" {
		p = append(p, "voice.voice must be a preset voice name")
	}
	if !reLang.MatchString(c.Voice.Language) {
		p = append(p, "voice.language must be a BCP-47 code such as en-US")
	}
	if c.Voice.IdleSeconds < 15 || c.Voice.IdleSeconds > 300 {
		p = append(p, "voice.idle_seconds must be 15–300")
	}
	if c.Voice.TokenMinutes < 2 || c.Voice.TokenMinutes > 30 {
		p = append(p, "voice.token_minutes must be 2–30")
	}
	if c.Room.UpcomingCount < 1 || c.Room.UpcomingCount > 20 {
		p = append(p, "room.upcoming_count must be 1–20")
	}
	return p
}

// LevelFor returns the visual level for a remaining duration.
func (c CueConfig) LevelFor(remaining time.Duration) string {
	if remaining <= 0 {
		return LevelTime
	}
	level := LevelNormal
	for _, t := range c.Thresholds { // sorted descending
		if remaining <= time.Duration(t.Seconds)*time.Second {
			level = t.Level
		}
	}
	return level
}

// AppliesTo reports whether slots of the given type get cues and a countdown.
func (c CueConfig) AppliesTo(slotType string) bool {
	for _, t := range c.Types {
		if t == slotType {
			return true
		}
	}
	return false
}
