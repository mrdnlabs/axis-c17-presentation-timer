package device

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"c17timer/internal/config"
	"c17timer/internal/presenter"
	"c17timer/internal/vapix"
)

// VAPIX drives a real AXIS C17 through local (or remote) VAPIX.
type VAPIX struct {
	c *vapix.Client

	mu        sync.Mutex
	caps      *Capabilities
	lightFn   string
	lightTask string
}

// NewVAPIX returns a VAPIX device.
func NewVAPIX(c *vapix.Client) *VAPIX { return &VAPIX{c: c} }

// Kind implements Device.
func (d *VAPIX) Kind() string { return "vapix" }

// ShowText implements Device: a static (non-scrolling) notification.
func (d *VAPIX) ShowText(ctx context.Context, f presenter.Frame, expiryMs int) error {
	n := vapix.Notification{Message: f.Text, TextColor: f.TextColor, BackgroundColor: f.Background, TextSize: f.TextSize, ScrollSpeed: 0}
	if expiryMs > 0 {
		n.Duration = &vapix.DisplayDuration{Type: "time", Value: expiryMs}
	}
	_, err := d.c.ShowNotification(ctx, n)
	return err
}

// StopText implements Device.
func (d *VAPIX) StopText(ctx context.Context) error {
	_, err := d.c.StopNotification(ctx)
	return err
}

func (d *VAPIX) capsFor(ctx context.Context, lc config.LightConfig) *Capabilities {
	d.mu.Lock()
	c := d.caps
	d.mu.Unlock()
	if c == nil {
		probed := d.Probe(ctx, lc)
		c = &probed
	}
	return c
}

// SetLight implements Device. It stops this app's previous task, then starts
// the requested pattern continuously.
func (d *VAPIX) SetLight(ctx context.Context, level string, lvl config.LightLevel, lc config.LightConfig) error {
	if lvl.Off {
		return d.StopLight(ctx)
	}
	caps := d.capsFor(ctx, lc)
	if !caps.Light.Supported || caps.Light.Function == "" {
		return fmt.Errorf("no usable signalling LED function: %s", caps.Light.Detail)
	}
	var fn *vapix.LightFunction
	for i := range caps.Light.Functions {
		if caps.Light.Functions[i].Function == caps.Light.Function {
			fn = &caps.Light.Functions[i]
		}
	}
	if fn == nil {
		return errors.New("light function disappeared; probe again")
	}
	body, pattern, err := ResolveLight(*fn, lvl, lc.Priority)
	if err != nil {
		return fmt.Errorf("level %s: %w", level, err)
	}
	d.mu.Lock()
	prevFn, prevTask := d.lightFn, d.lightTask
	d.mu.Unlock()
	if prevTask != "" {
		_ = d.c.StopTask(ctx, prevFn, prevTask)
	}
	task, _, err := d.c.StartPattern(ctx, fn.Function, pattern, body)
	if err != nil {
		return err
	}
	d.mu.Lock()
	d.lightFn, d.lightTask = fn.Function, task
	d.mu.Unlock()
	return nil
}

// StopLight implements Device (only this app's task when it is known).
func (d *VAPIX) StopLight(ctx context.Context) error {
	d.mu.Lock()
	fn, task := d.lightFn, d.lightTask
	d.mu.Unlock()
	if fn == "" {
		return nil
	}
	err := d.c.StopTask(ctx, fn, task)
	if err == nil {
		d.mu.Lock()
		d.lightTask = ""
		d.mu.Unlock()
	}
	return err
}

// PlayClip implements Device.
func (d *VAPIX) PlayClip(ctx context.Context, clip, volume int) error {
	caps := d.capsFor(ctx, config.LightConfig{})
	vol := false
	for _, o := range caps.Audio.PlayOptions {
		vol = vol || o == "volume"
	}
	_, err := d.c.PlayClip(ctx, clip, volume, vol)
	return err
}

// TimeSync implements Device.
func (d *VAPIX) TimeSync(ctx context.Context) (vapix.TimeSync, error) { return d.c.NTPStatus(ctx) }

// SetDisplayBrightness implements Device (speaker-display-settings, admin).
func (d *VAPIX) SetDisplayBrightness(ctx context.Context, adaptive bool, level int) error {
	return d.c.SetDisplayBrightness(ctx, adaptive, level)
}

// Probe implements Device: discover model, APIs, LED functions and clips.
func (d *VAPIX) Probe(ctx context.Context, lc config.LightConfig) Capabilities {
	c := Capabilities{ProbedAt: time.Now(), Kind: d.Kind()}
	if info, err := d.c.BasicDeviceInfo(ctx); err == nil {
		c.Info = &info
	}
	if apis, err := d.c.DiscoverAPIs(ctx); err == nil {
		for k := range apis {
			c.APIs = append(c.APIs, k)
		}
		sort.Strings(c.APIs)
	}
	c.Display.ChannelCaps = ChannelCaps{Supported: true, Detail: "speaker-display-notification.v1 (beta); verified on first use"}
	if len(c.APIs) > 0 && !contains(c.APIs, "speaker-display-notification") {
		c.Display.ChannelCaps = ChannelCaps{Supported: false, Detail: "speaker-display-notification API not listed by /config/discover"}
	}
	if b, err := d.c.GetDisplayBrightness(ctx); err == nil {
		c.Display.Brightness = &b
	}
	if fns, err := d.c.LightFunctions(ctx); err != nil {
		c.Light.Detail = "siren-and-light: " + err.Error()
	} else {
		c.Light.Functions = fns
		c.Light.Function, c.Light.Detail = PickLightFunction(fns, lc.Function)
		c.Light.Supported = c.Light.Function != ""
	}
	if clips, err := d.c.Clips(ctx); err != nil {
		c.Audio.Detail = "media clips: " + err.Error()
	} else {
		c.Audio.Clips, c.Audio.Supported = clips, true
		if len(clips) == 0 {
			c.Audio.Detail = "no media clips uploaded"
		}
	}
	if opts, err := d.c.PlayOptions(ctx); err == nil {
		c.Audio.PlayOptions = opts
	}
	d.mu.Lock()
	d.caps = &c
	d.mu.Unlock()
	return c
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// PickLightFunction chooses the LED function: the configured name, else one
// whose name contains "signal" (never a strobe or siren by default).
func PickLightFunction(fns []vapix.LightFunction, configured string) (string, string) {
	if configured != "" {
		for _, f := range fns {
			if strings.EqualFold(f.Function, configured) {
				return f.Function, "configured"
			}
		}
		return "", fmt.Sprintf("configured light function %q not found", configured)
	}
	for _, f := range fns {
		if strings.EqualFold(f.FunctionClass, "LIGHT") && strings.Contains(strings.ToLower(f.Function), "signal") {
			return f.Function, "auto-selected"
		}
	}
	var names []string
	for _, f := range fns {
		names = append(names, f.Function+"/"+f.FunctionClass)
	}
	return "", "no signalling LED found (functions: " + strings.Join(names, ", ") + "); choose one in settings"
}

var colorFallbacks = map[string][]string{
	"amber":  {"yellow", "orange"},
	"yellow": {"amber", "orange"},
	"orange": {"amber", "yellow"},
	"green":  {"turquoise"},
}

// ResolveLight maps a configured level onto what the function supports.
func ResolveLight(fn vapix.LightFunction, lvl config.LightLevel, priority int) (vapix.LightStart, string, error) {
	var pat *vapix.LightPattern
	for i := range fn.Patterns {
		if strings.EqualFold(fn.Patterns[i].Pattern, lvl.Pattern) {
			pat = &fn.Patterns[i]
		}
	}
	if pat == nil {
		for i := range fn.Patterns {
			if strings.EqualFold(fn.Patterns[i].Pattern, "steady") {
				pat = &fn.Patterns[i]
			}
		}
	}
	if pat == nil {
		return vapix.LightStart{}, "", fmt.Errorf("pattern %q is not supported", lvl.Pattern)
	}
	color := ""
	for _, want := range append([]string{lvl.Color}, colorFallbacks[strings.ToLower(lvl.Color)]...) {
		for _, have := range pat.Colors {
			if strings.EqualFold(have, want) {
				color = have
				break
			}
		}
		if color != "" {
			break
		}
	}
	if color == "" && len(pat.Colors) > 0 {
		return vapix.LightStart{}, "", fmt.Errorf("colour %q is not supported by %s (has %s)", lvl.Color, pat.Pattern, strings.Join(pat.Colors, ", "))
	}
	body := vapix.LightStart{}
	if color != "" {
		body.Colors = []string{color}
	}
	// On limited power (e.g. PoE class 4) only intensityLimited values are allowed.
	intensities := pat.Intensity
	if strings.EqualFold(fn.PowerMode, "LIMITED") && len(pat.IntensityLimited) > 0 && !(len(pat.IntensityLimited) == 1 && pat.IntensityLimited[0] == 0) {
		intensities = pat.IntensityLimited
	}
	if v, ok := nearest(intensities, lvl.Intensity); ok {
		body.Intensity = &v
	}
	if v, ok := nearest(pat.Speed, lvl.Speed); ok {
		body.Speed = &v
	}
	if v, ok := nearest(pat.Priority, priority); ok {
		body.Priority = &v
	}
	return body, pat.Pattern, nil
}

func nearest(allowed []int, want int) (int, bool) {
	if len(allowed) == 0 {
		return 0, false
	}
	best := allowed[0]
	for _, a := range allowed {
		if abs(a-want) < abs(best-want) {
			best = a
		}
	}
	return best, true
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
