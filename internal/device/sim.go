package device

import (
	"context"
	"errors"
	"sync"
	"time"

	"c17timer/internal/config"
	"c17timer/internal/presenter"
	"c17timer/internal/vapix"
)

// Sim is an in-memory device for development and tests. It records what a
// real C17 would show; FailNext makes the next calls fail (health testing).
type Sim struct {
	mu         sync.Mutex
	Text       *presenter.Frame
	Light      string
	LightLevel config.LightLevel // settings of the last SetLight (brightness = Intensity)
	LightSets  int
	Clips      []int
	Brightness vapix.DisplayBrightness
	Latency    time.Duration
	failNext   int
}

// NewSim returns a simulator (display brightness adaptive, like a C1710 out of the box).
func NewSim() *Sim {
	return &Sim{Brightness: vapix.DisplayBrightness{Adaptive: true, Manual: 6, MinAdaptive: 1, MaxAdaptive: 6}}
}

// Kind implements Device.
func (s *Sim) Kind() string { return "simulator" }

// FailNext makes the next n calls fail.
func (s *Sim) FailNext(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failNext = n
}

func (s *Sim) call(ctx context.Context) error {
	s.mu.Lock()
	lat := s.Latency
	fail := s.failNext > 0
	if fail {
		s.failNext--
	}
	s.mu.Unlock()
	if lat > 0 {
		select {
		case <-time.After(lat):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if fail {
		return errors.New("simulated device failure")
	}
	return nil
}

// ShowText implements Device.
func (s *Sim) ShowText(ctx context.Context, f presenter.Frame, _ int) error {
	if err := s.call(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Text = &f
	return nil
}

// StopText implements Device.
func (s *Sim) StopText(ctx context.Context) error {
	if err := s.call(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Text = nil
	return nil
}

// SetLight implements Device.
func (s *Sim) SetLight(ctx context.Context, level string, lvl config.LightLevel, _ config.LightConfig) error {
	if err := s.call(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Light, s.LightLevel = level, lvl
	s.LightSets++
	return nil
}

// SetDisplayBrightness implements Device.
func (s *Sim) SetDisplayBrightness(ctx context.Context, adaptive bool, level int) error {
	if err := s.call(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Brightness.Adaptive = adaptive
	if !adaptive {
		s.Brightness.Manual = level
	}
	return nil
}

// StopLight implements Device.
func (s *Sim) StopLight(ctx context.Context) error {
	if err := s.call(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Light = ""
	return nil
}

// PlayClip implements Device.
func (s *Sim) PlayClip(ctx context.Context, clip, _ int) error {
	if err := s.call(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Clips = append(s.Clips, clip)
	return nil
}

// TimeSync implements Device (the simulator's host clock is assumed synced).
func (s *Sim) TimeSync(context.Context) (vapix.TimeSync, error) {
	return vapix.TimeSync{Enabled: true, Synced: true}, nil
}

// Probe implements Device with a plausible C17-like capability set.
func (s *Sim) Probe(context.Context, config.LightConfig) Capabilities {
	i := func(v int) *int { return &v }
	s.mu.Lock()
	b := s.Brightness
	s.mu.Unlock()
	return Capabilities{
		ProbedAt: time.Now(), Kind: s.Kind(),
		Info:    &vapix.DeviceInfo{Model: "Simulator", FullName: "Simulated C17 display speaker", Firmware: "n/a"},
		Display: DisplayCaps{ChannelCaps: ChannelCaps{Supported: true, Detail: "simulated 1920×480 display"}, Brightness: &b},
		// Like the C1710's SignalingLED: limited power allows brightness 1–4 of 1–5.
		Light: LightCaps{ChannelCaps: ChannelCaps{Supported: true}, Function: "SignalingLED", Functions: []vapix.LightFunction{{
			Function: "SignalingLED", FunctionClass: "LIGHT", PowerMode: "LIMITED",
			Patterns: []vapix.LightPattern{{Pattern: "Steady", Colors: []string{"red", "green", "blue", "amber", "white", "yellow"}, Intensity: []int{1, 2, 3, 4, 5}, IntensityLimited: []int{1, 2, 3, 4}, Speed: []int{1}, Priority: []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}, MinNbrColors: i(1), MaxNbrColors: i(1)}},
		}}},
		Audio: AudioCaps{ChannelCaps: ChannelCaps{Supported: true}, Clips: []vapix.Clip{{ID: 0, Name: "Chime soft"}, {ID: 1, Name: "Chime double"}, {ID: 2, Name: "Chime triple"}}, PlayOptions: []string{"volume"}},
	}
}
