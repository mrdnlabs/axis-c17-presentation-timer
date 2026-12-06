// Package server is the HTTP surface: role-by-path access, JSON commands,
// Server-Sent Events, MCP, the voice relay and the static UI.
package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"

	"c17timer/internal/clock"
	"c17timer/internal/config"
	"c17timer/internal/csvimport"
	"c17timer/internal/device"
	"c17timer/internal/engine"
	"c17timer/internal/mcp"
	"c17timer/internal/store"
	"c17timer/internal/voice"
)

// Options configure the server.
type Options struct {
	BasePath       string // "/local/c17timer"
	Version        string
	DevUsers       []DevUser
	AllowedOrigins []string
	UI             fs.FS // contains moderator/, room/, admin/, shared/
	MaxStreams     int
}

// Server wires HTTP to the engine and outputs.
type Server struct {
	opt     Options
	eng     *engine.Engine
	worker  *device.Worker
	cfg     *config.Store
	secrets *config.SecretStore
	audit   *store.Audit
	relay   *voice.Relay
	mcp     *mcp.Server
	hub     *Hub
	clock   *clock.AgendaClock
	csrf    string
	started time.Time
}

// New builds the server and registers config/test commands on the engine.
func New(opt Options, eng *engine.Engine, worker *device.Worker, cfg *config.Store, secrets *config.SecretStore,
	audit *store.Audit, relay *voice.Relay, ac *clock.AgendaClock) *Server {
	if opt.MaxStreams <= 0 {
		opt.MaxStreams = 64
	}
	opt.BasePath = "/" + strings.Trim(opt.BasePath, "/")
	s := &Server{opt: opt, eng: eng, worker: worker, cfg: cfg, secrets: secrets, audit: audit, relay: relay,
		mcp: mcp.New(eng, opt.Version), clock: ac, csrf: newToken(), started: time.Now()}
	s.hub = NewHub(opt.MaxStreams, s.project)
	eng.Subscribe(s.hub.Publish)
	cfg.Subscribe(func(config.Config) { s.hub.Publish(eng.Snapshot()) }) // e.g. room settings changed
	worker.OnState(s.hub.PublishOutput)
	s.registerCommands()
	return s
}

// Heartbeats sends SSE heartbeats until ctx ends.
func (s *Server) Heartbeats(ctx context.Context) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.hub.Heartbeat(s.clock.Now().Agenda)
		}
	}
}

// Handler returns the HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	b := s.opt.BasePath
	mux.HandleFunc("GET "+b+"/{scope}/api/session", s.scoped(engine.RolePublic, s.handleSession))
	mux.HandleFunc("GET "+b+"/{scope}/api/snapshot", s.scoped(engine.RolePublic, s.handleSnapshot))
	mux.HandleFunc("GET "+b+"/{scope}/api/events", s.scoped(engine.RolePublic, s.handleEvents))
	mux.HandleFunc("GET "+b+"/{scope}/api/health", s.scoped(engine.RoleViewer, s.handleHealth))
	mux.HandleFunc("GET "+b+"/{scope}/api/output", s.scoped(engine.RoleOperator, s.handleOutput))
	mux.HandleFunc("GET "+b+"/{scope}/api/capabilities", s.scoped(engine.RoleOperator, s.handleCapabilities))
	mux.HandleFunc("GET "+b+"/{scope}/api/export.csv", s.scoped(engine.RoleOperator, s.handleExport))
	mux.HandleFunc("GET "+b+"/{scope}/api/template.csv", s.scoped(engine.RoleOperator, s.handleTemplate))
	mux.HandleFunc("GET "+b+"/{scope}/api/audit", s.scoped(engine.RoleAdmin, s.handleAudit))
	mux.HandleFunc("POST "+b+"/{scope}/api/cmd/{name}", s.scoped(engine.RolePublic, s.write(s.handleCommand)))
	mux.HandleFunc("GET "+b+"/voice/ws", s.handleVoiceWS)
	for _, m := range []string{"POST", "GET", "DELETE"} { // GET/DELETE answer 405 (no server stream)
		mux.HandleFunc(m+" "+b+"/{scope}/mcp", s.scoped(engine.RoleViewer, s.handleMCP))
	}
	mux.HandleFunc("GET "+b+"/{scope}/{path...}", s.scoped(engine.RolePublic, s.handleUI))
	mux.HandleFunc("GET "+b+"/{$}", s.handleLauncher)
	return s.securityHeaders(mux)
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

type ctxKey int

const actorKey ctxKey = 1

// scoped resolves the scope's role, enforces min, and attaches the actor.
func (s *Server) scoped(min engine.Role, fn http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scope := r.PathValue("scope")
		role, ok := scopeRoles[scope]
		if !ok || strings.Contains(r.URL.Path, "..") {
			http.NotFound(w, r)
			return
		}
		if scope == "public" && !s.cfg.Get().Room.PublicEnabled {
			http.NotFound(w, r) // the anonymous room view is off unless an admin enables it
			return
		}
		if role < min {
			writeErr(w, &engine.Error{Code: engine.ErrForbidden, Message: fmt.Sprintf("This endpoint needs the %s role; this path grants %s.", min, role)})
			return
		}
		user, ok := s.devAuthorize(w, r, role)
		if !ok {
			return
		}
		if user == "" {
			user = usernameFromHeader(r.Header.Get("Authorization"))
		}
		origin := engine.OriginUI
		if r.Header.Get("X-Origin") == "voice" {
			origin = engine.OriginVoice
		}
		a := engine.Actor{User: user, Role: role, Origin: origin, Client: clean(r.Header.Get("X-Client-Name"), 48)}
		fn(w, r.WithContext(context.WithValue(r.Context(), actorKey, a)))
	}
}

func actorOf(r *http.Request) engine.Actor { return r.Context().Value(actorKey).(engine.Actor) }

// write guards state-changing browser requests: JSON body, same origin, CSRF token.
func (s *Server) write(fn http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.originAllowed(r) {
			writeErr(w, &engine.Error{Code: engine.ErrForbidden, Message: "Cross-origin requests are not allowed."})
			return
		}
		if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
			writeErr(w, &engine.Error{Code: engine.ErrBadRequest, Message: "Content-Type must be application/json."})
			return
		}
		if tok := r.Header.Get("X-CSRF-Token"); tok == "" || tok != s.csrf {
			writeErr(w, &engine.Error{Code: engine.ErrForbidden, Message: "Missing or expired CSRF token; reload the session.", Details: map[string]any{"csrf": "invalid"}})
			return
		}
		fn(w, r)
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, e *engine.Error) {
	writeJSON(w, e.Status(), map[string]any{"ok": false, "error": e})
}

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	a := actorOf(r)
	cfg := s.cfg.Get()
	resp := map[string]any{"role": a.Role.String(), "user": a.User, "server_time": s.clock.Now().Agenda, "version": s.opt.Version,
		"room": map[string]any{"show_countdown": cfg.Room.ShowCountdown, "show_presenters": cfg.Room.ShowPresenters, "upcoming_count": cfg.Room.UpcomingCount}}
	if a.Role >= engine.RoleOperator {
		resp["csrf_token"] = s.csrf
		resp["voice"] = s.relay.Status()
		resp["display"] = map[string]any{"mode": cfg.Display.Mode, "colors": cfg.Display.Colors, "time_text": cfg.Display.TimeText}
		resp["cues"] = cfg.Cues
	}
	writeJSON(w, http.StatusOK, resp)
}

// project returns what a role may see: operators get everything; room views
// get the room projection, without presenter names when Setup hides them.
func (s *Server) project(snap *engine.Snapshot, role engine.Role) *engine.Snapshot {
	if role >= engine.RoleOperator || snap == nil {
		return snap
	}
	p := snap.ForRole(role)
	if !s.cfg.Get().Room.ShowPresenters {
		p = p.WithoutPresenters()
	}
	return p
}

func (s *Server) handleSnapshot(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.project(s.eng.Snapshot(), actorOf(r).Role))
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	s.hub.Serve(w, r, actorOf(r).Role)
}

func (s *Server) handleOutput(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.worker.State())
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	snap := s.eng.Snapshot()
	out := s.worker.State()
	status := "ok"
	for _, h := range out.Health {
		if h.Status == "failed" || h.Status == "degraded" {
			status = "degraded"
		}
	}
	if snap.Storage != "" || !snap.Clock.Valid {
		status = "degraded"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": status, "version": s.opt.Version, "uptime_seconds": int64(time.Since(s.started).Seconds()),
		"armed": snap.Runtime.Armed, "state": snap.Runtime.State, "revision": snap.Revision, "clock_valid": snap.Clock.Valid,
		"storage_error": snap.Storage, "outputs": out.Health, "device": out.Device, "streams": s.hub.Count(), "voice": s.relay.Status(),
	})
}

func (s *Server) handleCapabilities(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	writeJSON(w, http.StatusOK, s.worker.Capabilities(ctx, r.URL.Query().Get("refresh") == "1"))
}

func (s *Server) handleExport(w http.ResponseWriter, _ *http.Request) {
	p := s.eng.Persisted()
	if p.Agenda == nil {
		writeErr(w, &engine.Error{Code: engine.ErrConflict, Message: "No agenda is loaded."})
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="agenda-`+p.Agenda.Date+`.csv"`)
	_, _ = w.Write(csvimport.Export(p.Agenda))
}

func (s *Server) handleTemplate(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="agenda-template.csv"`)
	_, _ = w.Write([]byte(csvimport.Template))
}

func (s *Server) handleAudit(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"records": s.audit.Recent(200)})
}

func (s *Server) handleCommand(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 400<<10))
	if err != nil {
		writeErr(w, &engine.Error{Code: engine.ErrBadRequest, Message: "Could not read the request body."})
		return
	}
	res, cerr := s.eng.Execute(actorOf(r), r.PathValue("name"), bytes.TrimSpace(raw))
	if cerr != nil {
		writeErr(w, cerr)
		return
	}
	snap := s.eng.Snapshot()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": res, "revision": snap.Revision, "seq": snap.Seq})
}

// handleVoiceWS relays a Gemini Live session for the moderator's phone. On the
// device Apache enforces the operator level for the "voice" proxy path.
func (s *Server) handleVoiceWS(w http.ResponseWriter, r *http.Request) {
	user, ok := s.devAuthorize(w, r, engine.RoleOperator)
	if !ok {
		return
	}
	if !s.originAllowed(r) {
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return
	}
	if user == "" {
		user = usernameFromHeader(r.Header.Get("Authorization"))
	}
	snap := s.eng.Snapshot()
	hint := "No agenda is loaded."
	if snap.Agenda != nil {
		hint = fmt.Sprintf("Agenda: %q, date %s, time zone %s (all times are local to this zone).", snap.Agenda.Label, snap.Agenda.Date, snap.Agenda.TimeZone)
	}
	a := engine.Actor{User: user, Role: engine.RoleOperator, Origin: engine.OriginVoice, Client: clean(r.Header.Get("X-Client-Name"), 48)}
	_ = s.audit.Append(engine.AuditRecord{At: time.Now(), Actor: a.Name(), Role: a.Role.String(), Origin: a.Origin, Op: "voice_session", Summary: "voice session opened"})
	s.relay.Serve(w, r, hint)
}

func (s *Server) handleMCP(w http.ResponseWriter, r *http.Request) {
	if !s.originAllowed(r) {
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return
	}
	a := actorOf(r)
	a.Origin = engine.OriginMCP
	if a.Client == "" {
		a.Client = clean(r.Header.Get("User-Agent"), 48)
	}
	if a.Role < engine.RoleViewer {
		http.NotFound(w, r)
		return
	}
	s.mcp.ServeHTTP(w, r, a)
}

// handleUI serves the page for the scope plus shared static assets.
func (s *Server) handleUI(w http.ResponseWriter, r *http.Request) {
	scope, p := r.PathValue("scope"), r.PathValue("path")
	var file string
	switch {
	case p == "" || p == "index.html":
		file = map[string]string{"op": "moderator/index.html", "admin": "admin/index.html", "view": "room/index.html", "public": "room/index.html"}[scope]
	case p == "room":
		file = "room/index.html"
	case strings.HasPrefix(p, "static/"):
		file = strings.TrimPrefix(p, "static/")
	default:
		http.NotFound(w, r)
		return
	}
	file = path.Clean(file)
	if strings.HasPrefix(file, "..") || strings.HasPrefix(file, "/") {
		http.NotFound(w, r)
		return
	}
	b, err := fs.ReadFile(s.opt.UI, file)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ct := mime.TypeByExtension(path.Ext(file))
	if ct == "" {
		ct = "application/octet-stream"
	}
	h := w.Header()
	// Revalidate every time (cheap 304s) so an update never mixes old and new modules.
	etag := fmt.Sprintf(`"%s-%08x"`, s.opt.Version, crc32.ChecksumIEEE(b))
	h.Set("ETag", etag)
	h.Set("Cache-Control", "no-cache")
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Type", ct)
	if strings.HasSuffix(file, ".html") {
		// Voice runs through the same-origin relay, so 'self' covers every connection.
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; "+
			"connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		h.Set("Permissions-Policy", "microphone=(self), camera=(), geolocation=()")
	}
	_, _ = w.Write(b)
}

// handleLauncher is only reachable in development (on the device Apache
// serves the settings page from html/).
func (s *Server) handleLauncher(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = fmt.Fprintf(w, `<!doctype html><meta charset="utf-8"><title>C17 Presenter Timer</title><body style="font:16px system-ui;padding:2rem">
<h1>C17 Presenter Timer %s</h1><ul><li><a href="op/">Moderator</a></li><li><a href="view/">Room projector</a></li><li><a href="admin/">Setup</a></li></ul>`, s.opt.Version)
}
