// Package mcp exposes the shared command layer as a Model Context Protocol
// server over Streamable HTTP (revision 2025-11-25; also 2025-06-18 and
// 2025-03-26). It is stateless: JSON responses only, no session ids, and no
// server-initiated stream (GET/DELETE return 405).
package mcp

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"c17timer/internal/engine"
)

// Supported protocol revisions, newest first.
var Supported = []string{"2025-11-25", "2025-06-18", "2025-03-26"}

const modernVersion = "2026-07-28"

// Server handles MCP requests for one engine.
type Server struct {
	eng     *engine.Engine
	version string
}

// New returns an MCP server.
func New(eng *engine.Engine, version string) *Server { return &Server{eng: eng, version: version} }

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   json.RawMessage `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

const instructions = `C17 Presenter Timer controls a live meeting agenda shown on an AXIS C17 display speaker and a room projector.
Read state with get_runtime and list_schedule (slot ids are stable). Schedule edits are two-step: preview_change returns the exact diff, a plain-language readback and a preview_token; apply_change commits it only if nobody changed the schedule since (else stale_preview: preview again). create_slot, delete_slot, update_slot and set_slot_times preview by default and commit with apply=true plus expected_revision.
Overlaps are rejected, never rippled: to move later slots too, use include_following. Warnings marked requires_ack need the user's explicit confirmation, then pass their codes in acknowledge.
Live controls: set_hold (held=true/false), advance (Next; pass expected_current_slot_id), set_muted. Confirm with the user before multi-slot changes or anything that changes what is live now, and report success only after a committed result.`

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func reply(w http.ResponseWriter, id json.RawMessage, result any) {
	writeJSON(w, http.StatusOK, map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func fail(w http.ResponseWriter, status int, id json.RawMessage, e rpcError) {
	body := map[string]any{"jsonrpc": "2.0", "error": e}
	if len(id) > 0 {
		body["id"] = id
	}
	writeJSON(w, status, body)
}

func supported(v string) bool {
	for _, s := range Supported {
		if s == v {
			return true
		}
	}
	return false
}

// ServeHTTP handles one MCP HTTP request for actor (role from the URL path;
// Origin checked by the caller).
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request, actor engine.Actor) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "this MCP server does not offer a server-initiated stream; use POST", http.StatusMethodNotAllowed)
		return
	}
	if acc := r.Header.Get("Accept"); acc != "" && !strings.Contains(acc, "application/json") && !strings.Contains(acc, "*/*") {
		http.Error(w, "Accept must include application/json", http.StatusNotAcceptable)
		return
	}
	hv := r.Header.Get("MCP-Protocol-Version")
	if hv != "" && !supported(hv) {
		fail(w, http.StatusBadRequest, nil, rpcError{Code: -32022, Message: "Unsupported protocol version", Data: map[string]any{"supported": Supported, "requested": hv}})
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 512<<10))
	if err != nil {
		fail(w, http.StatusBadRequest, nil, rpcError{Code: -32700, Message: "Parse error"})
		return
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) > 0 && raw[0] == '[' {
		fail(w, http.StatusBadRequest, nil, rpcError{Code: -32600, Message: "Batch requests are not supported"})
		return
	}
	var req rpcRequest
	if err := json.Unmarshal(raw, &req); err != nil || req.JSONRPC != "2.0" {
		fail(w, http.StatusBadRequest, nil, rpcError{Code: -32700, Message: "Parse error: expected a JSON-RPC 2.0 message"})
		return
	}
	if req.Method == "" { // a response from the client (we never send requests)
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if len(req.ID) == 0 || string(req.ID) == "null" { // notification
		w.WriteHeader(http.StatusAccepted)
		return
	}
	var meta struct {
		Meta map[string]any `json:"_meta"`
	}
	_ = json.Unmarshal(req.Params, &meta)
	if v, ok := meta.Meta["io.modelcontextprotocol/protocolVersion"].(string); ok && !supported(v) {
		fail(w, http.StatusBadRequest, req.ID, rpcError{Code: -32022, Message: "Unsupported protocol version", Data: map[string]any{"supported": Supported, "requested": v}})
		return
	}
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		v := Supported[0]
		if supported(p.ProtocolVersion) {
			v = p.ProtocolVersion
		}
		reply(w, req.ID, map[string]any{
			"protocolVersion": v,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": "c17-presenter-timer", "title": "C17 Presenter Timer", "version": s.version},
			"instructions":    instructions,
		})
	case "ping":
		reply(w, req.ID, map[string]any{})
	case "tools/list":
		reply(w, req.ID, map[string]any{"tools": s.tools(actor.Role)})
	case "tools/call":
		s.call(w, req, actor)
	case "server/discover":
		fail(w, http.StatusBadRequest, req.ID, rpcError{Code: -32022, Message: "Unsupported protocol version", Data: map[string]any{"supported": Supported, "requested": modernVersion}})
	default:
		fail(w, http.StatusOK, req.ID, rpcError{Code: -32601, Message: "Method not found: " + req.Method})
	}
}

func annotations(c engine.Command) map[string]any {
	readOnly := !c.Mutating && c.MutatesIf == nil && c.MinRole <= engine.RoleViewer
	a := map[string]any{"readOnlyHint": readOnly, "openWorldHint": false}
	if !readOnly {
		destructive := false
		switch c.Name {
		case "delete_slot", "apply_import", "apply_change", "undo_change", "reset_runtime", "load_demo_agenda", "set_rehearsal_clock":
			destructive = true
		}
		a["destructiveHint"] = destructive
		switch c.Name {
		case "set_hold", "set_muted", "set_armed", "set_cue_config", "set_config":
			a["idempotentHint"] = true
		default:
			a["idempotentHint"] = false
		}
	}
	return a
}

func title(name string) string {
	parts := strings.Split(name, "_")
	for i, p := range parts {
		if p != "" {
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	return strings.Join(parts, " ")
}

func (s *Server) tools(role engine.Role) []map[string]any {
	var out []map[string]any
	for _, c := range s.eng.Commands() {
		if role < c.MinRole || c.Schema == nil {
			continue
		}
		out = append(out, map[string]any{
			"name": c.Name, "title": title(c.Name), "description": c.Description,
			"inputSchema": c.Schema, "annotations": annotations(c),
		})
	}
	return out
}

func (s *Server) call(w http.ResponseWriter, req rpcRequest, actor engine.Actor) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
		fail(w, http.StatusOK, req.ID, rpcError{Code: -32602, Message: "Invalid params: name is required"})
		return
	}
	known := false
	for _, c := range s.eng.Commands() {
		if c.Name == p.Name && actor.Role >= c.MinRole && c.Schema != nil {
			known = true
		}
	}
	if !known {
		fail(w, http.StatusOK, req.ID, rpcError{Code: -32602, Message: "Unknown tool: " + p.Name})
		return
	}
	res, err := s.eng.Execute(actor, p.Name, p.Arguments)
	if err != nil {
		body := map[string]any{"error": err}
		b, _ := json.Marshal(body)
		reply(w, req.ID, map[string]any{
			"content":           []map[string]any{{"type": "text", "text": err.Code + ": " + err.Message + "\n" + string(b)}},
			"structuredContent": body,
			"isError":           true,
		})
		return
	}
	b, _ := json.Marshal(res)
	var structured any = res
	var probe any
	if json.Unmarshal(b, &probe) == nil {
		if _, isObj := probe.(map[string]any); !isObj {
			structured = map[string]any{"result": probe}
		}
	}
	reply(w, req.ID, map[string]any{
		"content":           []map[string]any{{"type": "text", "text": string(b)}},
		"structuredContent": structured,
		"isError":           false,
	})
}
