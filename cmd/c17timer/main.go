// Command c17timer is the C17 Presenter Timer ACAP. On the device it runs with
// no flags: state in ./localdata, HTTP on loopback behind the AXIS OS reverse
// proxy, outputs through local VAPIX. For development run with -dev.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	_ "golang.org/x/crypto/x509roots/fallback" // CA roots if the device has none (outbound TLS to the voice provider)

	"c17timer/internal/clock"
	"c17timer/internal/config"
	"c17timer/internal/device"
	"c17timer/internal/engine"
	"c17timer/internal/server"
	"c17timer/internal/store"
	"c17timer/internal/vapix"
	"c17timer/internal/voice"
	"c17timer/web"
)

var version = "dev"

func main() {
	dev := flag.Bool("dev", false, "development mode: simulator device, ./dev-data, listen on 127.0.0.1:8017")
	dataDir := flag.String("data", "", "state directory (default ./localdata, or ./dev-data with -dev)")
	listen := flag.String("listen", "", "listen address (default 127.0.0.1:2017, or 127.0.0.1:8017 with -dev)")
	base := flag.String("base", "/local/c17timer", "URL base path (must match the reverse proxy)")
	deviceFlag := flag.String("device", "", "outputs: local (on-device VAPIX), sim, or https://host / http://host (remote device; credentials from -device-env)")
	deviceEnv := flag.String("device-env", ".env.devices", "env file with C17_USER and C17_PASS for a remote device")
	deviceInsecure := flag.Bool("device-insecure", false, "remote https device: skip certificate verification (LAN only)")
	devUsers := flag.String("dev-users", "", "development only: JSON users file enforcing Basic auth per role")
	secretsEnv := flag.String("secrets-env", "", "development only: env file providing gemini_api_key / GEMINI_API_KEY")
	tlsCert := flag.String("tls-cert", "", "development only: serve HTTPS with this certificate")
	tlsKey := flag.String("tls-key", "", "development only: key for -tls-cert")
	allowOrigin := flag.String("allow-origin", "", "comma-separated extra origins allowed for browser writes and MCP")
	flag.Parse()

	logger := log.New(os.Stderr, "[c17timer] ", log.LstdFlags)
	logf := logger.Printf
	if *dataDir == "" {
		*dataDir = map[bool]string{true: "dev-data", false: "localdata"}[*dev]
	}
	if *listen == "" {
		*listen = map[bool]string{true: "127.0.0.1:8017", false: "127.0.0.1:2017"}[*dev]
	}
	if *deviceFlag == "" {
		*deviceFlag = map[bool]string{true: "sim", false: "local"}[*dev]
	}
	if err := checkListen(*listen, *dev, *devUsers != "", *tlsCert != ""); err != nil {
		logger.Fatal(err)
	}

	ac := clock.NewAgendaClock(clock.NewSystem(), 2*time.Second)
	dir, err := store.Open(*dataDir)
	if err != nil {
		logger.Fatalf("data dir: %v", err)
	}
	cfg := config.Defaults()
	if found, err := dir.Load("config.json", &cfg); err != nil {
		logf("config.json unreadable (%v); using defaults", err)
		cfg = config.Defaults()
	} else if found {
		cfg.Normalize()
		if p := cfg.Validate(); len(p) > 0 {
			logf("config.json invalid (%s); using defaults", strings.Join(p, "; "))
			cfg = config.Defaults()
		}
	}
	cfgStore := config.NewStore(cfg, func(c config.Config) error { return dir.Save("config.json", c, 0o600) })
	var sec config.Secrets
	if _, err := dir.Load("secrets.json", &sec); err != nil {
		logf("secrets.json unreadable: %v", err)
	}
	fallback := map[string]string{}
	if *secretsEnv != "" {
		if !*dev {
			logger.Fatal("-secrets-env is a development option")
		}
		if v := readEnvKey(*secretsEnv, "gemini_api_key", "GEMINI_API_KEY"); v != "" {
			fallback[config.SecretGeminiKey] = v
		}
	}
	if v := os.Getenv("GEMINI_API_KEY"); v != "" && *dev {
		fallback[config.SecretGeminiKey] = v
	}
	secrets := config.NewSecretStore(sec, fallback, func(s config.Secrets) error { return dir.Save("secrets.json", s, 0o600) })
	audit := store.OpenAudit(dir, 512<<10, 500)

	dev2, err := buildDevice(*deviceFlag, *deviceEnv, *deviceInsecure)
	if err != nil {
		logger.Fatalf("device: %v", err)
	}
	eng := engine.New(engine.Options{Clock: ac, Config: cfgStore, Logf: logf,
		Persist:   func(p *engine.Persisted) error { return dir.Save("state.json", p, 0o600) },
		Audit:     func(r engine.AuditRecord) { _ = audit.Append(r) },
		Preflight: func() []engine.Warning { return timePreflight(dev2) }})
	worker := device.NewWorker(dev2, cfgStore, ac, logf)
	eng.Subscribe(worker.SetSnapshot)
	eng.SubscribeCues(worker.Cue)
	relay := voice.NewRelay(cfgStore, secrets, eng.Commands, "", logf)

	var users []server.DevUser
	if *devUsers != "" {
		if !*dev {
			logger.Fatal("-dev-users is a development option")
		}
		if users, err = server.LoadDevUsers(*devUsers); err != nil {
			logger.Fatalf("dev users: %v", err)
		}
	}
	var origins []string
	for _, o := range strings.Split(*allowOrigin, ",") {
		if o = strings.TrimSpace(o); o != "" {
			origins = append(origins, o)
		}
	}
	srv := server.New(server.Options{BasePath: *base, Version: version, DevUsers: users, AllowedOrigins: origins, UI: web.FS()},
		eng, worker, cfgStore, secrets, audit, relay, ac)

	var persisted engine.Persisted
	if found, err := dir.Load("state.json", &persisted); err != nil {
		logf("state.json unreadable (%v); starting empty", err)
	} else if found {
		if persisted.Runtime != nil && persisted.Runtime.Armed {
			worker.CleanupOnStart()
		}
		eng.Restore(&persisted)
		logf("restored state: revision %d", persisted.Revision)
	}
	worker.SetSnapshot(eng.Snapshot())

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	stopTicks := make(chan struct{})
	go eng.Run(stopTicks, 250*time.Millisecond)
	workerCtx, stopWorker := context.WithCancel(context.Background())
	workerDone := make(chan struct{})
	go func() { worker.Run(workerCtx); close(workerDone) }()
	go srv.Heartbeats(ctx)

	httpSrv := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second, MaxHeaderBytes: 64 << 10}
	listeners := []net.Listener{}
	l, err := net.Listen("tcp", *listen)
	if err != nil {
		logger.Fatalf("listen %s: %v", *listen, err)
	}
	listeners = append(listeners, l)
	if host, port, _ := net.SplitHostPort(*listen); host == "127.0.0.1" && !*dev {
		// Apache may resolve "localhost" to ::1; serve both loopbacks.
		if l6, err := net.Listen("tcp", net.JoinHostPort("::1", port)); err == nil {
			listeners = append(listeners, l6)
		}
	}
	for _, ln := range listeners {
		go func(ln net.Listener) {
			var err error
			if *tlsCert != "" {
				err = httpSrv.ServeTLS(ln, *tlsCert, *tlsKey)
			} else {
				err = httpSrv.Serve(ln)
			}
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				logger.Fatalf("http: %v", err)
			}
		}(ln)
	}
	logf("version %s listening on %s%s (device: %s, data: %s)", version, *listen, *base, dev2.Kind(), *dataDir)

	<-ctx.Done()
	logf("shutting down")
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 3*time.Second)
	_ = httpSrv.Shutdown(shutCtx)
	shutCancel()
	close(stopTicks)
	stopWorker() // releases the display and LED
	select {
	case <-workerDone:
	case <-time.After(4 * time.Second):
	}
}

// timePreflight turns the device's NTP state into arm warnings (SRS §5:
// never arm silently on a clock that is not known to be right).
func timePreflight(d device.Device) []engine.Warning {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ts, err := d.TimeSync(ctx)
	switch {
	case err != nil:
		return []engine.Warning{{Code: "clock_unverified", RequiresAck: true,
			Message: "Could not read the device's time-sync status (" + err.Error() + "). Check NTP on the device before arming."}}
	case !ts.Enabled:
		return []engine.Warning{{Code: "ntp_disabled", RequiresAck: true,
			Message: "NTP is turned off on the device, so its clock may drift during the show."}}
	case !ts.Synced:
		return []engine.Warning{{Code: "clock_not_synced", RequiresAck: true,
			Message: "The device's NTP client is not synchronised yet. Wait for sync or check the NTP server before arming."}}
	}
	return nil
}

func checkListen(addr string, dev, haveUsers, haveTLS bool) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("listen %q: %w", addr, err)
	}
	ip := net.ParseIP(host)
	if host == "localhost" || (ip != nil && ip.IsLoopback()) {
		return nil
	}
	if !dev {
		return errors.New("on the device the server must listen on loopback only; Apache provides TLS and authentication")
	}
	if !haveUsers || !haveTLS {
		return errors.New("a non-loopback listen address needs -dev-users and -tls-cert (no anonymous writes, no plain-text passwords)")
	}
	return nil
}

func buildDevice(kind, envFile string, insecure bool) (device.Device, error) {
	switch {
	case kind == "sim":
		return device.NewSim(), nil
	case kind == "local":
		c, err := vapix.New(vapix.Options{Base: "http://127.0.0.12", Creds: &vapix.ServiceAccount{Account: "c17timer"}})
		if err != nil {
			return nil, err
		}
		return device.NewVAPIX(c), nil
	case strings.HasPrefix(kind, "https://") || strings.HasPrefix(kind, "http://"):
		user, pass := readEnvKey(envFile, "C17_USER"), readEnvKey(envFile, "C17_PASS")
		if user == "" {
			return nil, fmt.Errorf("%s needs C17_USER and C17_PASS", envFile)
		}
		c, err := vapix.New(vapix.Options{Base: kind, Creds: vapix.Static{User: user, Pass: pass}, Insecure: insecure})
		if err != nil {
			return nil, err
		}
		return device.NewVAPIX(c), nil
	}
	return nil, fmt.Errorf("unknown -device %q", kind)
}

// readEnvKey returns the first of keys found in a KEY=value file.
func readEnvKey(path string, keys ...string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	vals := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if k, v, ok := strings.Cut(line, "="); ok && !strings.HasPrefix(line, "#") {
			vals[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	for _, k := range keys {
		if v := vals[k]; v != "" {
			return v
		}
	}
	return ""
}
