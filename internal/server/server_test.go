package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"c17timer/internal/clock"
	"c17timer/internal/config"
	"c17timer/internal/device"
	"c17timer/internal/engine"
	"c17timer/internal/store"
	"c17timer/internal/voice"
)

const base = "/local/c17timer"

func newTestServer(t *testing.T, users []DevUser) (*httptest.Server, *engine.Engine) {
	t.Helper()
	chi, _ := time.LoadLocation("America/Chicago")
	fc := clock.NewFake(time.Date(2027, 1, 19, 8, 0, 0, 0, chi))
	ac := clock.NewAgendaClock(fc, 2*time.Second)
	cfg := config.NewStore(config.Defaults(), nil)
	secrets := config.NewSecretStore(config.Secrets{}, nil, nil)
	dir, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	eng := engine.New(engine.Options{Clock: ac, Config: cfg})
	worker := device.NewWorker(device.NewSim(), cfg, ac, nil)
	relay := voice.NewRelay(cfg, secrets, eng.Commands, "", nil)
	ui := fstest.MapFS{
		"room/index.html":      {Data: []byte("<!doctype html><title>room</title>")},
		"moderator/index.html": {Data: []byte("<!doctype html><title>moderator</title>")},
		"shared/api.js":        {Data: []byte("export {}")},
	}
	s := New(Options{BasePath: base, Version: "test", DevUsers: users, UI: ui}, eng, worker, cfg, secrets, store.OpenAudit(dir, 1<<20, 50), relay, ac)
	zero := 0
	if _, e := eng.LoadDemoAgenda(engine.Actor{Role: engine.RoleAdmin}, engine.DemoRequest{StartInMinutes: &zero}); e != nil {
		t.Fatal(e)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return ts, eng
}

type client struct {
	t    *testing.T
	url  string
	csrf string
	user string
	pass string
}

func (c *client) do(method, path, body string, hdr map[string]string) (int, map[string]any, http.Header) {
	c.t.Helper()
	req, _ := http.NewRequest(method, c.url+base+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.csrf != "" {
		req.Header.Set("X-CSRF-Token", c.csrf)
	}
	if c.user != "" {
		req.SetBasicAuth(c.user, c.pass)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out, resp.Header
}

func (c *client) login() {
	_, s, _ := c.do("GET", "/op/api/session", "", nil)
	c.csrf, _ = s["csrf_token"].(string)
	if c.csrf == "" {
		c.t.Fatal("no csrf token in session")
	}
}

func TestWritesNeedCSRFJSONAndSameOrigin(t *testing.T) {
	ts, _ := newTestServer(t, nil)
	c := &client{t: t, url: ts.URL}
	if code, _, _ := c.do("POST", "/op/api/cmd/set_armed", `{"armed":true}`, nil); code != http.StatusForbidden {
		t.Fatalf("missing CSRF token: got %d", code)
	}
	c.login()
	if code, _, _ := c.do("POST", "/op/api/cmd/set_armed", `{"armed":true}`, map[string]string{"Origin": "https://evil.example"}); code != http.StatusForbidden {
		t.Fatalf("cross-origin write: got %d", code)
	}
	if code, _, _ := c.do("POST", "/op/api/cmd/set_armed", `armed=true`, map[string]string{"Content-Type": "application/x-www-form-urlencoded"}); code != http.StatusBadRequest {
		t.Fatalf("form-encoded write: got %d", code)
	}
	code, out, _ := c.do("POST", "/op/api/cmd/set_armed", `{"armed":true}`, map[string]string{"Origin": ts.URL})
	if code != http.StatusOK || out["ok"] != true {
		t.Fatalf("same-origin write: %d %v", code, out)
	}
	if code, _, _ := c.do("GET", "/op/api/cmd/set_armed", "", nil); code == http.StatusOK {
		t.Fatal("GET must never run a command")
	}
}

func TestRolesComeFromThePath(t *testing.T) {
	ts, eng := newTestServer(t, nil)
	c := &client{t: t, url: ts.URL}
	c.login()
	if code, out, _ := c.do("POST", "/view/api/cmd/set_hold", `{"held":true}`, nil); code != http.StatusForbidden {
		t.Fatalf("viewer path must not mutate: %d %v", code, out)
	}
	if code, _, _ := c.do("POST", "/op/api/cmd/load_demo_agenda", `{}`, nil); code != http.StatusForbidden {
		t.Fatalf("operator path must not run admin commands: %d", code)
	}
	if code, _, _ := c.do("GET", "/public/api/snapshot", "", nil); code != http.StatusNotFound {
		t.Fatalf("anonymous room view must be off by default: %d", code)
	}
	if code, _, _ := c.do("GET", "/nosuchscope/api/snapshot", "", nil); code != http.StatusNotFound {
		t.Fatalf("unknown scope: %d", code)
	}
	notes := "caterer 11:45"
	p, _ := eng.PreviewChange(engine.Actor{Role: engine.RoleOperator}, engine.ChangeRequest{Kind: engine.KindUpdate, Slot: "Lunch", Notes: &notes})
	if _, e := eng.ApplyChange(engine.Actor{Role: engine.RoleOperator}, engine.ApplyRequest{PreviewToken: p.Token}); e != nil {
		t.Fatal(e)
	}
	if code, _, _ := c.do("POST", "/admin/api/cmd/set_config", `{"room":{"public_enabled":true}}`, nil); code != http.StatusOK {
		t.Fatalf("enable public view: %d", code)
	}
	code, snap, _ := c.do("GET", "/public/api/snapshot", "", nil)
	if code != http.StatusOK {
		t.Fatalf("public snapshot: %d", code)
	}
	b, _ := json.Marshal(snap)
	if strings.Contains(string(b), notes) || strings.Contains(string(b), "next_action") {
		t.Fatal("room projection leaked private data")
	}
	if code, _, _ := c.do("POST", "/public/api/cmd/set_hold", `{"held":true}`, nil); code != http.StatusForbidden {
		t.Fatalf("anonymous writes must be refused: %d", code)
	}
	if code, _, _ := c.do("GET", "/op/api/snapshot", "", nil); code != http.StatusOK {
		t.Fatal("operator snapshot")
	}
}

func TestDevUsersEmulateApache(t *testing.T) {
	ts, _ := newTestServer(t, []DevUser{{Name: "mod", Password: "m", Role: "operator"}, {Name: "proj", Password: "p", Role: "viewer"}})
	c := &client{t: t, url: ts.URL}
	if code, _, _ := c.do("GET", "/op/api/session", "", nil); code != http.StatusUnauthorized {
		t.Fatalf("no credentials: %d", code)
	}
	c.user, c.pass = "proj", "p"
	if code, _, _ := c.do("GET", "/op/api/session", "", nil); code != http.StatusForbidden {
		t.Fatalf("viewer on operator path: %d", code)
	}
	if code, _, _ := c.do("GET", "/view/api/snapshot", "", nil); code != http.StatusOK {
		t.Fatalf("viewer on view path: %d", code)
	}
	c.user, c.pass = "mod", "m"
	if code, s, _ := c.do("GET", "/op/api/session", "", nil); code != http.StatusOK || s["user"] != "mod" {
		t.Fatalf("operator session: %d %v", code, s)
	}
}

func rpc(c *client, scope, body string, hdr map[string]string) (int, map[string]any) {
	h := map[string]string{"Accept": "application/json, text/event-stream", "MCP-Protocol-Version": "2025-11-25"}
	for k, v := range hdr {
		h[k] = v
	}
	code, out, _ := c.do("POST", "/"+scope+"/mcp", body, h)
	return code, out
}

func TestMCPContract(t *testing.T) {
	ts, _ := newTestServer(t, nil)
	c := &client{t: t, url: ts.URL}
	code, out := rpc(c, "op", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`, nil)
	if code != 200 || out["result"].(map[string]any)["protocolVersion"] != "2025-06-18" {
		t.Fatalf("initialize: %d %v", code, out)
	}
	if code, _ := rpc(c, "op", `{"jsonrpc":"2.0","method":"notifications/initialized"}`, nil); code != http.StatusAccepted {
		t.Fatalf("notification: %d", code)
	}
	count := func(scope string) int {
		_, out := rpc(c, scope, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, nil)
		return len(out["result"].(map[string]any)["tools"].([]any))
	}
	if v, o, a := count("view"), count("op"), count("admin"); !(v < o && o < a) || v != 4 {
		t.Fatalf("tools per role view=%d op=%d admin=%d", v, o, a)
	}
	_, out = rpc(c, "op", `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"get_runtime","arguments":{}}}`, nil)
	if res := out["result"].(map[string]any); res["isError"] != false || res["structuredContent"] == nil {
		t.Fatalf("tools/call: %v", out)
	}
	_, out = rpc(c, "view", `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"set_hold","arguments":{"held":true}}}`, nil)
	if e, _ := out["error"].(map[string]any); e == nil || e["code"].(float64) != -32602 {
		t.Fatalf("a viewer must not see operator tools: %v", out)
	}
	_, out = rpc(c, "op", `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"set_hold","arguments":{"held":true}}}`, nil)
	if res := out["result"].(map[string]any); res["isError"] != true {
		t.Fatalf("hold while disarmed must be a tool error: %v", out)
	}
	if code, _ := rpc(c, "op", `[{"jsonrpc":"2.0","id":6,"method":"ping"}]`, nil); code != http.StatusBadRequest {
		t.Fatalf("batch: %d", code)
	}
	if code, _ := rpc(c, "op", `{"jsonrpc":"2.0","id":7,"method":"ping"}`, map[string]string{"Origin": "http://evil.example"}); code != http.StatusForbidden {
		t.Fatalf("bad origin: %d", code)
	}
	if code, out := rpc(c, "op", `{"jsonrpc":"2.0","id":8,"method":"tools/list"}`, map[string]string{"MCP-Protocol-Version": "2026-07-28"}); code != http.StatusBadRequest || out["error"].(map[string]any)["code"].(float64) != -32022 {
		t.Fatalf("modern revision: %d %v", code, out)
	}
	if code, _, _ := c.do("GET", "/op/mcp", "", nil); code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /mcp: %d", code)
	}
	if code, _, _ := c.do("POST", "/public/mcp", `{"jsonrpc":"2.0","id":9,"method":"ping"}`, nil); code != http.StatusNotFound {
		t.Fatalf("public MCP: %d", code)
	}
}

func TestUIServingHeaders(t *testing.T) {
	ts, _ := newTestServer(t, nil)
	c := &client{t: t, url: ts.URL}
	code, _, h := c.do("GET", "/view/", "", nil)
	if code != 200 || !strings.Contains(h.Get("Content-Security-Policy"), "script-src 'self'") || h.Get("X-Frame-Options") != "DENY" {
		t.Fatalf("room page headers: %d %v", code, h)
	}
	if code, _, _ := c.do("GET", "/op/static/../../go.mod", "", nil); code != http.StatusNotFound {
		t.Fatalf("traversal: %d", code)
	}
	if code, _, h := c.do("GET", "/op/static/shared/api.js", "", nil); code != 200 || !strings.Contains(h.Get("Content-Type"), "javascript") {
		t.Fatalf("asset: %d %v", code, h.Get("Content-Type"))
	}
}

func TestRoomHidesPresentersAndAssetsRevalidate(t *testing.T) {
	ts, _ := newTestServer(t, nil)
	c := &client{t: t, url: ts.URL}
	c.login()
	_, snap, _ := c.do("GET", "/view/api/snapshot", "", nil)
	if b, _ := json.Marshal(snap); !strings.Contains(string(b), "Mark Reyes") {
		t.Fatal("presenters are shown by default")
	}
	if code, _, _ := c.do("POST", "/admin/api/cmd/set_config", `{"room":{"show_presenters":false},"request_id":"cfg-1"}`, nil); code != http.StatusOK {
		t.Fatalf("set_config with request_id: %d", code)
	}
	_, snap, _ = c.do("GET", "/view/api/snapshot", "", nil)
	if b, _ := json.Marshal(snap); strings.Contains(string(b), "Mark Reyes") {
		t.Fatal("room projection still carries presenter names")
	}
	_, opSnap, _ := c.do("GET", "/op/api/snapshot", "", nil)
	if b, _ := json.Marshal(opSnap); !strings.Contains(string(b), "Mark Reyes") {
		t.Fatal("moderators must keep presenter names")
	}
	_, _, h := c.do("GET", "/op/static/shared/api.js", "", nil)
	if h.Get("ETag") == "" || h.Get("Cache-Control") != "no-cache" {
		t.Fatalf("asset caching headers: %v", h)
	}
	if code, _, _ := c.do("GET", "/op/static/shared/api.js", "", map[string]string{"If-None-Match": h.Get("ETag")}); code != http.StatusNotModified {
		t.Fatalf("revalidation: %d", code)
	}
}
