package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"c17timer/internal/config"
	"c17timer/internal/engine"
)

func obj(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

// ConfigView is get_config's result: settings plus which secrets exist.
type ConfigView struct {
	Config  config.Config     `json:"config"`
	Secrets map[string]string `json:"secrets"`
}

func cfgErr(err error) *engine.Error {
	var ve *config.ValidationError
	if errors.As(err, &ve) {
		return &engine.Error{Code: engine.ErrInvalidRange, Message: "Settings were not saved: " + ve.Error(), Details: map[string]any{"problems": ve.Problems}}
	}
	return &engine.Error{Code: engine.ErrInternal, Message: "Saving settings failed: " + err.Error()}
}

// withoutRequestID strips the request_id idempotency key from a partial
// config document (it is handled by the command layer, not a setting).
func withoutRequestID(raw json.RawMessage) (json.RawMessage, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	delete(m, "request_id")
	return json.Marshal(m)
}

// mergeStrict decodes raw onto dst, rejecting unknown fields (partial update).
func mergeStrict(raw json.RawMessage, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

func (s *Server) registerCommands() {
	s.eng.Register(engine.Command{Name: "get_config", MinRole: engine.RoleOperator,
		Description: "Current settings (cues, display, light, audio, voice, room). Secrets are never returned, only whether they are configured.",
		Schema:      obj(map[string]any{}),
		Run: func(a engine.Actor, raw json.RawMessage) (any, *engine.Error) {
			return ConfigView{Config: s.cfg.Get(), Secrets: s.secrets.Configured()}, nil
		}})
	s.eng.Register(engine.Command{Name: "set_cue_config", MinRole: engine.RoleOperator, Mutating: true,
		Description: "Change countdown cues: thresholds [{seconds, level normal|warning|final, clip}], zero_cue, zero_clip, types, time_linger_seconds. Fields not given are kept.",
		Schema: obj(map[string]any{
			"thresholds": map[string]any{"type": "array", "items": obj(map[string]any{"seconds": map[string]any{"type": "integer"}, "level": map[string]any{"type": "string", "enum": []string{"normal", "warning", "final"}}, "clip": map[string]any{"type": "integer", "description": "Media clip number, -1 = silent"}}, "seconds", "level", "clip")},
			"zero_cue":   map[string]any{"type": "boolean"}, "zero_clip": map[string]any{"type": "integer"},
			"types":               map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": []string{"talk", "break", "qa", "other"}}},
			"time_linger_seconds": map[string]any{"type": "integer"}, "request_id": map[string]any{"type": "string"},
		}),
		Run: func(a engine.Actor, raw json.RawMessage) (any, *engine.Error) {
			var decodeErr error
			cfg, err := s.cfg.Update(func(c *config.Config) {
				var wrapper struct {
					config.CueConfig
					RequestID string `json:"request_id"`
				}
				wrapper.CueConfig = c.Cues
				decodeErr = mergeStrict(raw, &wrapper)
				c.Cues = wrapper.CueConfig
			})
			if decodeErr != nil {
				return nil, &engine.Error{Code: engine.ErrBadRequest, Message: "Invalid input: " + decodeErr.Error()}
			}
			if err != nil {
				return nil, cfgErr(err)
			}
			s.auditCmd(a, "set_cue_config", "cue settings changed")
			return ConfigView{Config: cfg, Secrets: s.secrets.Configured()}, nil
		}})
	s.eng.Register(engine.Command{Name: "set_config", MinRole: engine.RoleAdmin, Mutating: true,
		Description: "Change settings (partial: only the given sections/fields change): event, cues, display, light, audio, voice, room.",
		Schema:      map[string]any{"type": "object", "description": "A partial config document as returned by get_config.config."},
		Run: func(a engine.Actor, raw json.RawMessage) (any, *engine.Error) {
			raw, rerr := withoutRequestID(raw)
			if rerr != nil {
				return nil, &engine.Error{Code: engine.ErrBadRequest, Message: "Invalid input: " + rerr.Error()}
			}
			var decodeErr error
			cfg, err := s.cfg.Update(func(c *config.Config) { decodeErr = mergeStrict(raw, c) })
			if decodeErr != nil {
				return nil, &engine.Error{Code: engine.ErrBadRequest, Message: "Invalid input: " + decodeErr.Error()}
			}
			if err != nil {
				return nil, cfgErr(err)
			}
			s.auditCmd(a, "set_config", "settings changed")
			return ConfigView{Config: cfg, Secrets: s.secrets.Configured()}, nil
		}})
	s.eng.Register(engine.Command{Name: "set_secret", MinRole: engine.RoleAdmin, Mutating: true,
		Description: "Store a provider credential on the device (write-only; never returned). name: gemini_api_key.",
		Schema:      obj(map[string]any{"name": map[string]any{"type": "string", "enum": []string{config.SecretGeminiKey}}, "value": map[string]any{"type": "string"}, "request_id": map[string]any{"type": "string"}}, "name", "value"),
		Run: func(a engine.Actor, raw json.RawMessage) (any, *engine.Error) {
			req, err := engine.Decode[struct {
				Name      string `json:"name"`
				Value     string `json:"value"`
				RequestID string `json:"request_id"`
			}](raw)
			if err != nil {
				return nil, err
			}
			if req.Value == "" {
				return nil, &engine.Error{Code: engine.ErrBadRequest, Message: "value is empty; use clear_secret to remove it."}
			}
			if serr := s.secrets.Set(req.Name, req.Value); serr != nil {
				return nil, &engine.Error{Code: engine.ErrBadRequest, Message: serr.Error()}
			}
			s.auditCmd(a, "set_secret", req.Name+" stored")
			return map[string]any{"secrets": s.secrets.Configured()}, nil
		}})
	s.eng.Register(engine.Command{Name: "clear_secret", MinRole: engine.RoleAdmin, Mutating: true,
		Description: "Remove a stored provider credential.",
		Schema:      obj(map[string]any{"name": map[string]any{"type": "string", "enum": []string{config.SecretGeminiKey}}, "request_id": map[string]any{"type": "string"}}, "name"),
		Run: func(a engine.Actor, raw json.RawMessage) (any, *engine.Error) {
			req, err := engine.Decode[struct {
				Name      string `json:"name"`
				RequestID string `json:"request_id"`
			}](raw)
			if err != nil {
				return nil, err
			}
			if serr := s.secrets.Set(req.Name, ""); serr != nil {
				return nil, &engine.Error{Code: engine.ErrBadRequest, Message: serr.Error()}
			}
			s.auditCmd(a, "clear_secret", req.Name+" cleared")
			return map[string]any{"secrets": s.secrets.Configured()}, nil
		}})
	s.eng.Register(engine.Command{Name: "test_output", MinRole: engine.RoleOperator, Mutating: true,
		Description: "Explicit, labelled output test: channel display (shows TEST for 5 s), light (level normal|warning|final|time for 6 s) or audio (plays clip). Display/light tests need the show disarmed.",
		Schema: obj(map[string]any{"channel": map[string]any{"type": "string", "enum": []string{"display", "light", "audio"}},
			"level": map[string]any{"type": "string", "enum": []string{"normal", "warning", "final", "time"}}, "clip": map[string]any{"type": "integer"}, "request_id": map[string]any{"type": "string"}}, "channel"),
		Run: func(a engine.Actor, raw json.RawMessage) (any, *engine.Error) {
			req, err := engine.Decode[struct {
				Channel   string `json:"channel"`
				Level     string `json:"level"`
				Clip      *int   `json:"clip"`
				RequestID string `json:"request_id"`
			}](raw)
			if err != nil {
				return nil, err
			}
			clip := -1
			if req.Clip != nil {
				clip = *req.Clip
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if terr := s.worker.TestOutput(ctx, req.Channel, req.Level, clip); terr != nil {
				return nil, &engine.Error{Code: engine.ErrConflict, Message: "Test failed: " + terr.Error()}
			}
			s.auditCmd(a, "test_output", req.Channel+" test")
			return map[string]any{"status": "sent", "output": s.worker.State()}, nil
		}})
	s.eng.Register(engine.Command{Name: "probe_device", MinRole: engine.RoleOperator,
		Description: "Re-discover what the device supports: display API, LED functions/patterns/colours, media clips and play options.",
		Schema:      obj(map[string]any{}),
		Run: func(a engine.Actor, raw json.RawMessage) (any, *engine.Error) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			return s.worker.Capabilities(ctx, true), nil
		}})
}

func (s *Server) auditCmd(a engine.Actor, op, summary string) {
	_ = s.audit.Append(engine.AuditRecord{At: time.Now(), Actor: a.Name(), Role: a.Role.String(), Origin: a.Origin, Client: a.Client, Op: op, Summary: summary})
}
