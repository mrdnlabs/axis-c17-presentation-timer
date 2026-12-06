// Command c17spike is the hardware capability spike from SRS §6/§11: it
// exercises the C17 display, signalling LED and audio clips over VAPIX from a
// laptop and records a feature matrix with latencies.
//
//	go run ./cmd/c17spike -env .env.devices -run info,display,expiry,light,audio
//
// Credentials come from the env file (C17_HOST, C17_USER, C17_PASS); never
// pass them on the command line.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"c17timer/internal/config"
	"c17timer/internal/device"
	"c17timer/internal/vapix"
)

type step struct {
	Name     string         `json:"name"`
	OK       bool           `json:"ok"`
	Detail   string         `json:"detail"`
	Data     map[string]any `json:"data,omitempty"`
	Duration string         `json:"duration"`
}

type report struct {
	At     time.Time `json:"at"`
	Target string    `json:"target"`
	Steps  []step    `json:"steps"`
}

func loadEnv(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			out[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return out, sc.Err()
}

type stats struct{ lat []time.Duration }

func (s *stats) add(d time.Duration) { s.lat = append(s.lat, d) }
func (s *stats) summary() map[string]any {
	if len(s.lat) == 0 {
		return map[string]any{"n": 0}
	}
	l := append([]time.Duration(nil), s.lat...)
	sort.Slice(l, func(i, j int) bool { return l[i] < l[j] })
	p := func(q float64) int64 { return l[int(float64(len(l)-1)*q)].Milliseconds() }
	return map[string]any{"n": len(l), "p50_ms": p(0.5), "p95_ms": p(0.95), "max_ms": l[len(l)-1].Milliseconds()}
}

func main() {
	envFile := flag.String("env", ".env.devices", "file with C17_HOST, C17_USER, C17_PASS")
	useHTTPS := flag.Bool("https", false, "use HTTPS (Basic auth under the default policy) instead of HTTP (Digest)")
	insecure := flag.Bool("insecure", false, "with -https: skip certificate verification (self-signed LAN device)")
	caFile := flag.String("ca", "", "with -https: PEM file to trust")
	run := flag.String("run", "info,display,expiry,light,audio", "steps to run")
	countdown := flag.Duration("countdown", 30*time.Second, "length of the 1 Hz display refresh test")
	clipName := flag.String("clip", "Ding-dong", "media clip name (or number) for the audio test")
	volume := flag.Int("volume", 25, "clip volume 1–1000 for the audio test")
	outDir := flag.String("out", "spike-reports", "directory for the JSON/Markdown report (git-ignored)")
	flag.Parse()

	env, err := loadEnv(*envFile)
	if err != nil {
		fail("reading env file: %v", err)
	}
	host := env["C17_HOST"]
	if host == "" || env["C17_USER"] == "" {
		fail("env file needs C17_HOST, C17_USER and C17_PASS")
	}
	base := "http://" + host
	if *useHTTPS {
		base = "https://" + host
	}
	c, err := vapix.New(vapix.Options{Base: base, Creds: vapix.Static{User: env["C17_USER"], Pass: env["C17_PASS"]}, Insecure: *insecure, CAFile: *caFile, Timeout: 6 * time.Second})
	if err != nil {
		fail("client: %v", err)
	}
	rep := &report{At: time.Now(), Target: base}
	steps := map[string]bool{}
	for _, s := range strings.Split(*run, ",") {
		steps[strings.TrimSpace(s)] = true
	}
	ctx := context.Background()
	do := func(name string, fn func(s *step) error) {
		if !steps[strings.SplitN(name, ".", 2)[0]] {
			return
		}
		s := step{Name: name, Data: map[string]any{}}
		start := time.Now()
		err := fn(&s)
		s.Duration = time.Since(start).Round(time.Millisecond).String()
		s.OK = err == nil
		if err != nil {
			s.Detail = strings.TrimSpace(s.Detail + " ERROR: " + err.Error())
		}
		mark := "PASS"
		if !s.OK {
			mark = "FAIL"
		}
		fmt.Printf("[%s] %-22s %s\n", mark, name, s.Detail)
		rep.Steps = append(rep.Steps, s)
	}

	do("info.device", func(s *step) error {
		info, err := c.BasicDeviceInfo(ctx)
		s.Data["info"] = info
		s.Detail = fmt.Sprintf("%s, AXIS OS %s, %s", info.FullName, info.Firmware, info.Architecture)
		return err
	})
	do("info.apis", func(s *step) error {
		apis, err := c.DiscoverAPIs(ctx)
		keys := make([]string, 0, len(apis))
		for k := range apis {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		s.Data["apis"] = keys
		s.Detail = fmt.Sprintf("%d device configuration APIs", len(keys))
		return err
	})
	do("info.display_settings", func(s *step) error {
		ds, err := c.DisplaySettings(ctx)
		s.Data["settings"] = ds
		if ps, ok := ds["powerSave"].(map[string]any); ok {
			s.Detail = fmt.Sprintf("powerSave.mode=%v", ps["mode"])
			if ps["mode"] != "alwaysOn" {
				s.Detail += " — WARNING: the display may blank during the show"
			}
		}
		return err
	})
	var fns []vapix.LightFunction
	do("info.light", func(s *step) error {
		var err error
		fns, err = c.LightFunctions(ctx)
		var parts []string
		for _, f := range fns {
			var pats []string
			for _, p := range f.Patterns {
				pats = append(pats, p.Pattern)
			}
			parts = append(parts, fmt.Sprintf("%s(%s, power=%s: %s)", f.Function, f.FunctionClass, f.PowerMode, strings.Join(pats, "/")))
		}
		fn, why := device.PickLightFunction(fns, "")
		s.Data["functions"] = fns
		s.Data["chosen"] = fn
		s.Detail = strings.Join(parts, "; ") + " → using " + fn + " (" + why + ")"
		return err
	})
	var clips []vapix.Clip
	do("info.audio", func(s *step) error {
		var err error
		clips, err = c.Clips(ctx)
		opts, oerr := c.PlayOptions(ctx)
		s.Data["clips"], s.Data["play_options"] = clips, opts
		s.Detail = fmt.Sprintf("%d clips; play options %v", len(clips), opts)
		if err == nil {
			err = oerr
		}
		return err
	})

	frame := func(text, fg, bg string, expiry int) vapix.Notification {
		n := vapix.Notification{Message: text, TextColor: fg, BackgroundColor: bg, TextSize: "large", ScrollSpeed: 0}
		if expiry > 0 {
			n.Duration = &vapix.DisplayDuration{Type: "time", Value: expiry}
		}
		return n
	}
	do("display.static", func(s *step) error {
		r, err := c.ShowNotification(ctx, frame("SPIKE 12:34", "#FFFFFF", "#000000", 0))
		if err != nil {
			return err
		}
		active, aerr := c.NotificationActive(ctx)
		s.Data["latency_ms"], s.Data["active"] = r.Latency.Milliseconds(), active
		s.Detail = fmt.Sprintf("shown in %d ms; active=%v (look: is 'SPIKE 12:34' large and centred?)", r.Latency.Milliseconds(), active)
		time.Sleep(3 * time.Second)
		return aerr
	})
	do("display.countdown_1hz", func(s *step) error {
		var st stats
		errs := 0
		end := time.Now().Add(*countdown)
		levels := []struct{ fg, bg string }{{"#FFFFFF", "#000000"}, {"#000000", "#FFB000"}, {"#FFFFFF", "#C8102E"}}
		for i := 0; time.Now().Before(end); i++ {
			left := time.Until(end)
			lv := levels[0]
			if left < *countdown/3 {
				lv = levels[2]
			} else if left < 2**countdown/3 {
				lv = levels[1]
			}
			t0 := time.Now()
			r, err := c.ShowNotification(ctx, frame(fmt.Sprintf("%02d:%02d", int(left.Minutes()), int(left.Seconds())%60), lv.fg, lv.bg, 0))
			if err != nil {
				errs++
			} else {
				st.add(r.Latency)
			}
			time.Sleep(time.Until(t0.Add(time.Second)))
		}
		s.Data["latency"], s.Data["errors"] = st.summary(), errs
		s.Detail = fmt.Sprintf("1 Hz updates for %s: latency %v, errors %d (look: flicker between digits?)", *countdown, st.summary(), errs)
		if errs > 0 {
			return fmt.Errorf("%d failed updates", errs)
		}
		return nil
	})
	do("expiry.refresh", func(s *step) error {
		// Short expiry (3 s) refreshed at 1 Hz: does the notification ever lapse?
		gaps := 0
		end := time.Now().Add(10 * time.Second)
		next := time.Now()
		for time.Now().Before(end) {
			if !time.Now().Before(next) {
				if _, err := c.ShowNotification(ctx, frame(fmt.Sprintf("00:%02d", int(time.Until(end).Seconds())), "#FFFFFF", "#000000", 3000)); err != nil {
					return err
				}
				next = next.Add(time.Second)
			}
			if a, err := c.NotificationActive(ctx); err == nil && !a {
				gaps++
			}
			time.Sleep(200 * time.Millisecond)
		}
		// Now stop refreshing, like a crashed app, and time how long the digits stay.
		stopAt := time.Now()
		lingered := time.Duration(-1)
		for time.Since(stopAt) < 8*time.Second {
			if a, err := c.NotificationActive(ctx); err == nil && !a {
				lingered = time.Since(stopAt)
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		s.Data["gaps"], s.Data["stale_visible_ms"] = gaps, lingered.Milliseconds()
		s.Detail = fmt.Sprintf("3 s expiry at 1 Hz: %d inactive samples; after refresh stopped the digits cleared in %v", gaps, lingered.Round(10*time.Millisecond))
		if lingered < 0 {
			return fmt.Errorf("notification did not expire within 8 s")
		}
		return nil
	})
	do("display.stop", func(s *step) error {
		r, err := c.StopNotification(ctx)
		if err != nil {
			return err
		}
		active, aerr := c.NotificationActive(ctx)
		s.Data["latency_ms"], s.Data["active_after"] = r.Latency.Milliseconds(), active
		s.Detail = fmt.Sprintf("stopped in %d ms; active=%v (device should show its idle clock)", r.Latency.Milliseconds(), active)
		if active {
			return fmt.Errorf("still active after stop")
		}
		return aerr
	})
	do("light.levels", func(s *step) error {
		fn, why := device.PickLightFunction(fns, "")
		if fn == "" {
			return fmt.Errorf("%s", why)
		}
		var lf vapix.LightFunction
		for _, f := range fns {
			if f.Function == fn {
				lf = f
			}
		}
		cfg := config.Defaults().Light
		var task string
		var results []string
		for _, level := range []string{config.LevelNormal, config.LevelWarning, config.LevelFinal, config.LevelTime} {
			body, pattern, err := device.ResolveLight(lf, cfg.Levels[level], cfg.Priority)
			if err != nil {
				return fmt.Errorf("%s: %w", level, err)
			}
			if task != "" {
				if err := c.StopTask(ctx, fn, task); err != nil {
					return fmt.Errorf("stopping task %s: %w", task, err)
				}
			}
			id, r, err := c.StartPattern(ctx, fn, pattern, body)
			if err != nil {
				return fmt.Errorf("%s: %w", level, err)
			}
			task = id
			results = append(results, fmt.Sprintf("%s=%s/%v/int %d (%d ms, task %s)", level, pattern, body.Colors, deref(body.Intensity), r.Latency.Milliseconds(), id))
			time.Sleep(2 * time.Second)
		}
		if err := c.StopTask(ctx, fn, task); err != nil {
			return fmt.Errorf("final stop: %w", err)
		}
		after, err := c.LightFunctions(ctx)
		if err != nil {
			return err
		}
		leftover := 0
		for _, f := range after {
			if f.Function == fn {
				leftover = len(f.Tasks)
			}
		}
		s.Data["levels"], s.Data["tasks_after_stop"] = results, leftover
		s.Detail = strings.Join(results, "; ") + fmt.Sprintf("; tasks left after stop: %d (look: green → yellow → yellow brighter → red?)", leftover)
		if leftover != 0 {
			return fmt.Errorf("our task was not stopped")
		}
		return nil
	})
	do("audio.clip", func(s *step) error {
		id := -1
		for _, cl := range clips {
			if strings.EqualFold(cl.Name, *clipName) || fmt.Sprint(cl.ID) == *clipName {
				id = cl.ID
			}
		}
		if id < 0 {
			return fmt.Errorf("clip %q not found", *clipName)
		}
		r, err := c.PlayClip(ctx, id, *volume, true)
		if err != nil {
			return err
		}
		s.Data["clip"], s.Data["latency_ms"], s.Data["reply"] = id, r.Latency.Milliseconds(), strings.TrimSpace(string(r.Body))
		time.Sleep(2500 * time.Millisecond)
		_, serr := c.StopClip(ctx)
		s.Detail = fmt.Sprintf("played clip %d (%s) at volume %d: %q in %d ms (listen: audible but not alarming?)", id, *clipName, *volume, strings.TrimSpace(string(r.Body)), r.Latency.Milliseconds())
		return serr
	})

	if err := os.MkdirAll(*outDir, 0o755); err == nil {
		stamp := rep.At.Format("20060102-150405")
		b, _ := json.MarshalIndent(rep, "", "  ")
		_ = os.WriteFile(filepath.Join(*outDir, "spike-"+stamp+".json"), b, 0o644)
		var md strings.Builder
		fmt.Fprintf(&md, "# C17 hardware spike %s\n\nTarget: %s\n\n| Step | Result | Detail |\n|---|---|---|\n", rep.At.Format(time.RFC3339), rep.Target)
		for _, s := range rep.Steps {
			res := "PASS"
			if !s.OK {
				res = "FAIL"
			}
			fmt.Fprintf(&md, "| %s | %s | %s |\n", s.Name, res, strings.ReplaceAll(s.Detail, "|", "/"))
		}
		_ = os.WriteFile(filepath.Join(*outDir, "spike-"+stamp+".md"), []byte(md.String()), 0o644)
		fmt.Println("report:", filepath.Join(*outDir, "spike-"+stamp+".md"))
	}
}

func deref(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "c17spike: "+format+"\n", args...)
	os.Exit(1)
}
