// Package device drives the presenter outputs (display text, signalling LED,
// audio clips) through an adapter: real VAPIX on the C17, or a simulator.
package device

import (
	"context"
	"time"

	"c17timer/internal/config"
	"c17timer/internal/presenter"
	"c17timer/internal/vapix"
)

// Device is one presenter output device.
type Device interface {
	Kind() string
	ShowText(ctx context.Context, f presenter.Frame, expiryMs int) error
	StopText(ctx context.Context) error
	// SetLight shows the LED level (pattern/colour resolved against capabilities).
	SetLight(ctx context.Context, level string, lvl config.LightLevel, lc config.LightConfig) error
	StopLight(ctx context.Context) error
	PlayClip(ctx context.Context, clip, volume int) error
	Probe(ctx context.Context, lc config.LightConfig) Capabilities
	// TimeSync reports the device's NTP state (for the arm preflight).
	TimeSync(ctx context.Context) (vapix.TimeSync, error)
	// SetDisplayBrightness sets the display backlight (device-wide): adaptive,
	// or a fixed level 1–7.
	SetDisplayBrightness(ctx context.Context, adaptive bool, level int) error
}

// Capabilities describe what the device supports (discovered, never assumed).
type Capabilities struct {
	ProbedAt time.Time         `json:"probed_at"`
	Kind     string            `json:"kind"`
	Info     *vapix.DeviceInfo `json:"info,omitempty"`
	APIs     []string          `json:"apis,omitempty"`
	Display  DisplayCaps       `json:"display"`
	Light    LightCaps         `json:"light"`
	Audio    AudioCaps         `json:"audio"`
}

// ChannelCaps is a generic channel capability.
type ChannelCaps struct {
	Supported bool   `json:"supported"`
	Detail    string `json:"detail,omitempty"`
}

// DisplayCaps adds the display's current brightness, when the device reports it.
type DisplayCaps struct {
	ChannelCaps
	Brightness *vapix.DisplayBrightness `json:"brightness,omitempty"`
}

// LightCaps lists LED functions and patterns.
type LightCaps struct {
	ChannelCaps
	Function  string                `json:"function,omitempty"`
	Functions []vapix.LightFunction `json:"functions,omitempty"`
}

// AudioCaps lists media clips and play options.
type AudioCaps struct {
	ChannelCaps
	Clips       []vapix.Clip `json:"clips,omitempty"`
	PlayOptions []string     `json:"play_options,omitempty"`
}

// Health is the status of one output channel.
type Health struct {
	Status              string     `json:"status"` // ok, degraded, failed, disabled, idle, unknown
	Detail              string     `json:"detail,omitempty"`
	LastOK              *time.Time `json:"last_ok,omitempty"`
	LastError           string     `json:"last_error,omitempty"`
	LastErrorAt         *time.Time `json:"last_error_at,omitempty"`
	ConsecutiveFailures int        `json:"consecutive_failures"`
	LastLatencyMs       int64      `json:"last_latency_ms"`
	Sent                int64      `json:"sent"`
}

// OutputState is what the outputs currently show, for "what the presenter sees".
type OutputState struct {
	Device   string            `json:"device"`
	Frame    presenter.Frame   `json:"frame"`
	Shown    *presenter.Frame  `json:"shown,omitempty"` // last frame the device accepted
	Light    string            `json:"light"`
	LastCue  *CueRecord        `json:"last_cue,omitempty"`
	Health   map[string]Health `json:"health"`
	Updated  time.Time         `json:"updated"`
	TestMode string            `json:"test_mode,omitempty"`
	// BrightnessError says why the display brightness setting was not applied.
	BrightnessError string `json:"brightness_error,omitempty"`
}

// CueRecord is a played (or suppressed) cue.
type CueRecord struct {
	At      time.Time `json:"at"`
	Seconds int       `json:"seconds"`
	Clip    int       `json:"clip"`
	Played  bool      `json:"played"`
	Reason  string    `json:"reason,omitempty"`
}
