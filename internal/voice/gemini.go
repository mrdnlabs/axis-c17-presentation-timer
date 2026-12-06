// Package voice relays a Gemini Live session between the moderator's phone and
// Google. AXIS OS Apache adds a Content-Security-Policy to every proxied page
// whose connect-src does not include Google, so the phone cannot open the
// provider WebSocket itself. Instead the phone opens a same-origin WebSocket to
// this app, and the app connects to Gemini Live with the key it holds.
//
// The device, not the phone, sends the session setup (model, instructions,
// tool declarations), so a tampered page cannot change the prompt or the tool
// list; the phone may only send audio, tool responses and text turns. Tools
// are still executed by the phone's allowlisted bridge through the normal
// command API (so confirmations happen on the phone). Nothing is recorded.
package voice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"c17timer/internal/config"
	"c17timer/internal/engine"
)

// DefaultEndpoint is the Gemini Live WebSocket (v1beta; API-key auth).
const DefaultEndpoint = "wss://generativelanguage.googleapis.com/ws/google.ai.generativelanguage.v1beta.GenerativeService.BidiGenerateContent"

// Status reports configuration and recent activity (no content).
type Status struct {
	Enabled     bool       `json:"enabled"`
	Configured  bool       `json:"configured"`
	Provider    string     `json:"provider"`
	Model       string     `json:"model"`
	Active      int        `json:"active_sessions"`
	LastStartAt *time.Time `json:"last_start_at,omitempty"`
	LastError   string     `json:"last_error,omitempty"`
}

// GatedTools need the moderator's explicit confirmation in the phone bridge.
var GatedTools = []string{"apply_change", "advance"}

// Relay runs voice sessions. Safe for concurrent use.
type Relay struct {
	cfg       *config.Store
	secrets   *config.SecretStore
	tools     func() []engine.Command
	endpoint  string
	maxActive int
	logf      func(string, ...any)

	mu     sync.Mutex
	active int
	status Status
}

// NewRelay returns a relay. tools lists all commands (voice-enabled ones are offered).
func NewRelay(cfg *config.Store, secrets *config.SecretStore, tools func() []engine.Command, endpoint string, logf func(string, ...any)) *Relay {
	if endpoint == "" {
		endpoint = DefaultEndpoint
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &Relay{cfg: cfg, secrets: secrets, tools: tools, endpoint: endpoint, maxActive: 2, logf: logf}
}

// Status returns the current status.
func (r *Relay) Status() Status {
	cfg := r.cfg.Get()
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.status
	s.Enabled, s.Provider, s.Model, s.Active = cfg.Voice.Enabled, cfg.Voice.Provider, cfg.Voice.Model, r.active
	s.Configured = r.secrets.Get(config.SecretGeminiKey) != ""
	return s
}

func (r *Relay) setErr(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err == nil {
		r.status.LastError = ""
	} else {
		r.status.LastError = err.Error()
	}
}

// Ready is the first message the phone receives once Gemini accepted the setup.
type Ready struct {
	Type        string   `json:"type"`
	Model       string   `json:"model"`
	Voice       string   `json:"voice"`
	IdleSeconds int      `json:"idle_seconds"`
	Tools       []string `json:"tools"`
	Gated       []string `json:"gated_tools"`
	ShareNames  bool     `json:"share_presenter_names"`
}

func notice(ctx context.Context, c *websocket.Conn, kind, msg string) {
	b, _ := json.Marshal(map[string]string{"type": kind, "message": msg})
	_ = c.Write(ctx, websocket.MessageText, b)
}

// Serve upgrades the phone connection and relays it to Gemini Live. The caller
// has already authenticated the request (operator role) and checked Origin.
func (r *Relay) Serve(w http.ResponseWriter, req *http.Request, agendaHint string) {
	phone, err := websocket.Accept(w, req, &websocket.AcceptOptions{InsecureSkipVerify: true}) // Origin checked by the server (X-Forwarded-Host aware)
	if err != nil {
		return
	}
	defer phone.CloseNow()
	phone.SetReadLimit(256 << 10)
	ctx := req.Context()
	cfg := r.cfg.Get().Voice
	key := r.secrets.Get(config.SecretGeminiKey)
	switch {
	case !cfg.Enabled:
		notice(ctx, phone, "error", "Voice is turned off in Setup.")
		phone.Close(websocket.StatusPolicyViolation, "voice disabled")
		return
	case key == "":
		notice(ctx, phone, "error", "No Gemini API key is configured on the device.")
		phone.Close(websocket.StatusPolicyViolation, "no key")
		return
	}
	r.mu.Lock()
	if r.active >= r.maxActive {
		r.mu.Unlock()
		notice(ctx, phone, "error", "Another voice session is already running.")
		phone.Close(websocket.StatusTryAgainLater, "busy")
		return
	}
	r.active++
	now := time.Now()
	r.status.LastStartAt = &now
	r.mu.Unlock()
	defer func() { r.mu.Lock(); r.active--; r.mu.Unlock() }()

	sessCtx, cancel := context.WithTimeout(ctx, 15*time.Minute) // Gemini audio sessions end at 15 min without compression
	defer cancel()
	dialCtx, dialCancel := context.WithTimeout(sessCtx, 15*time.Second)
	upstream, resp, err := websocket.Dial(dialCtx, r.endpoint, &websocket.DialOptions{
		HTTPHeader: http.Header{"x-goog-api-key": []string{key}},
		HTTPClient: &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	})
	dialCancel()
	if err != nil {
		if resp != nil {
			err = fmt.Errorf("%w (HTTP %d)", err, resp.StatusCode)
		}
		r.setErr(err)
		r.logf("voice: connecting to provider failed: %v", err)
		notice(ctx, phone, "error", "Could not reach the voice provider from the device: "+err.Error())
		phone.Close(websocket.StatusInternalError, "provider unreachable")
		return
	}
	defer upstream.CloseNow()
	upstream.SetReadLimit(4 << 20)

	setup, _ := json.Marshal(map[string]any{"setup": r.setup(cfg, agendaHint)})
	if err := upstream.Write(sessCtx, websocket.MessageText, setup); err != nil {
		r.setErr(err)
		notice(ctx, phone, "error", "Voice setup failed: "+err.Error())
		return
	}
	// Wait for setupComplete before telling the phone it can talk.
	waitCtx, waitCancel := context.WithTimeout(sessCtx, 15*time.Second)
	_, first, err := upstream.Read(waitCtx)
	waitCancel()
	if err != nil || !strings.Contains(string(first), "setupComplete") {
		if err == nil {
			err = fmt.Errorf("unexpected first message: %.200s", first)
		} else if cs := websocket.CloseStatus(err); cs != -1 {
			err = fmt.Errorf("provider closed the session (%d): %v", cs, err)
		}
		r.setErr(err)
		r.logf("voice: setup rejected: %v", err)
		notice(ctx, phone, "error", "The voice provider rejected the session: "+err.Error())
		return
	}
	r.setErr(nil)
	r.logf("voice: session started (%s)", cfg.Model)
	ready := Ready{Type: "ready", Model: cfg.Model, Voice: cfg.Voice, IdleSeconds: cfg.IdleSeconds, Gated: GatedTools, ShareNames: cfg.ShareNames}
	for _, c := range r.voiceCommands() {
		ready.Tools = append(ready.Tools, c.Name)
	}
	rb, _ := json.Marshal(ready)
	if err := phone.Write(sessCtx, websocket.MessageText, rb); err != nil {
		return
	}

	errc := make(chan error, 2)
	go func() { errc <- r.pumpPhone(sessCtx, phone, upstream) }()
	go func() { errc <- pumpProvider(sessCtx, upstream, phone) }()
	err = <-errc
	cancel()
	upstream.Close(websocket.StatusNormalClosure, "")
	phone.Close(websocket.StatusNormalClosure, "")
	r.logf("voice: session ended (%v)", errOrNil(err))
}

func errOrNil(err error) string {
	if err == nil || errors.Is(err, context.Canceled) || websocket.CloseStatus(err) == websocket.StatusNormalClosure {
		return "normal"
	}
	return err.Error()
}

// pumpPhone forwards only allowlisted client messages to the provider.
func (r *Relay) pumpPhone(ctx context.Context, phone, upstream *websocket.Conn) error {
	for {
		_, msg, err := phone.Read(ctx)
		if err != nil {
			return err
		}
		var probe map[string]json.RawMessage
		if json.Unmarshal(msg, &probe) != nil || len(probe) != 1 {
			continue
		}
		var allowed bool
		for k := range probe {
			allowed = k == "realtimeInput" || k == "toolResponse" || k == "clientContent"
		}
		if !allowed {
			continue // setup/contextUpdate etc. are reserved for the device
		}
		if err := upstream.Write(ctx, websocket.MessageText, msg); err != nil {
			return err
		}
	}
}

// pumpProvider forwards provider messages to the phone as text frames.
func pumpProvider(ctx context.Context, upstream, phone *websocket.Conn) error {
	for {
		_, msg, err := upstream.Read(ctx)
		if err != nil {
			return err
		}
		if err := phone.Write(ctx, websocket.MessageText, msg); err != nil {
			return err
		}
	}
}

func (r *Relay) voiceCommands() []engine.Command {
	var out []engine.Command
	for _, c := range r.tools() {
		if c.Voice {
			out = append(out, c)
		}
	}
	return out
}

// setup builds the BidiGenerateContentSetup (camelCase wire form).
func (r *Relay) setup(cfg config.VoiceConfig, agendaHint string) map[string]any {
	var decls []map[string]any
	for _, c := range r.voiceCommands() {
		d := map[string]any{"name": c.Name, "description": c.Description, "behavior": "BLOCKING"}
		params := geminiSchema(c.Schema)
		// The phone bridge owns request ids, acknowledgements and apply: the
		// model must not invent ids (a reused id would be deduplicated) or
		// skip the confirmation step.
		for _, hidden := range []string{"request_id", "acknowledge", "apply"} {
			delete(params["properties"].(map[string]any), hidden)
		}
		if req, ok := params["required"].([]string); ok {
			var keep []string
			for _, f := range req {
				if f != "request_id" && f != "acknowledge" && f != "apply" {
					keep = append(keep, f)
				}
			}
			params["required"] = keep
		}
		if len(params["properties"].(map[string]any)) > 0 {
			d["parameters"] = params // tools without arguments omit parameters entirely
		}
		decls = append(decls, d)
	}
	return map[string]any{
		"model": "models/" + cfg.Model,
		"generationConfig": map[string]any{
			"responseModalities": []string{"AUDIO"},
			"speechConfig": map[string]any{
				"voiceConfig":  map[string]any{"prebuiltVoiceConfig": map[string]any{"voiceName": cfg.Voice}},
				"languageCode": cfg.Language,
			},
		},
		"systemInstruction": map[string]any{"parts": []map[string]any{{"text": Instructions(agendaHint)}}},
		"tools":             []map[string]any{{"functionDeclarations": decls}},
		"realtimeInputConfig": map[string]any{
			"automaticActivityDetection": map[string]any{"silenceDurationMs": 700, "prefixPaddingMs": 200},
			"activityHandling":           "START_OF_ACTIVITY_INTERRUPTS",
		},
		"inputAudioTranscription":  map[string]any{},
		"outputAudioTranscription": map[string]any{},
	}
}

// Instructions is the system prompt for the voice assistant.
func Instructions(agendaHint string) string {
	return strings.TrimSpace(`
You are the voice assistant for the live agenda timer of a meeting. You can only act through the provided tools; every change goes through the same validated command layer as the moderator's buttons.

Rules:
1. Never speak tool names, JSON or arguments aloud. To act, call the tool.
2. Ground every request in real slots: use find_slots or list_schedule. If a name matches more than one slot, ask which one (say their start times). Do not guess.
3. Schedule changes: first preview (preview_change, or create_slot / delete_slot / set_slot_times without apply). Then read the preview's readback back to the user, briefly, including what stays fixed and any warning, and ask "Confirm?". Only after the user clearly says yes, call apply_change with the preview_token. Never set apply=true yourself.
4. If moving one slot would overlap others, say so and ask whether the following slots should move too (include_following) or something should get shorter.
5. Next (advance) changes what is live: say what will happen ("Next starts Mark Reyes now, ending 09:45") and wait for a yes before calling advance.
6. Hold, release, mute and unmute can be done immediately when clearly asked.
7. Report success only after a tool result says it was committed or applied. If a tool returns stale_preview, preview again and confirm again; never silently retry a different edit. If a tool result says confirmation is missing, ask the user to confirm.
8. Keep every reply to one short sentence: the moderator is running a live show. Use 24-hour times (HH:MM) in the agenda time zone.
9. Private notes are never available to you; do not ask for them.

` + agendaHint)
}

// geminiSchema converts a JSON Schema object into the OpenAPI-subset schema
// Gemini function declarations use (upper-case types, no additionalProperties).
func geminiSchema(in map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range in {
		switch k {
		case "type":
			if s, ok := v.(string); ok {
				out["type"] = strings.ToUpper(s)
			}
		case "description", "enum", "required", "format", "nullable":
			out[k] = v
		case "items":
			if m, ok := v.(map[string]any); ok {
				out["items"] = geminiSchema(m)
			}
		case "properties":
			if props, ok := v.(map[string]any); ok {
				conv := map[string]any{}
				for name, p := range props {
					if pm, ok := p.(map[string]any); ok {
						conv[name] = geminiSchema(pm)
					}
				}
				out["properties"] = conv
			}
		}
	}
	if _, ok := out["properties"]; !ok && out["type"] == "OBJECT" {
		out["properties"] = map[string]any{}
	}
	return out
}
