package voice

import (
	"encoding/json"
	"strings"
	"testing"

	"c17timer/internal/config"
	"c17timer/internal/engine"
)

func TestSetupHidesBridgeOwnedFields(t *testing.T) {
	cmds := []engine.Command{
		{Name: "get_runtime", Voice: true, Description: "state", Schema: map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false}},
		{Name: "set_hold", Voice: true, Description: "hold", Schema: map[string]any{"type": "object", "additionalProperties": false, "required": []string{"held"},
			"properties": map[string]any{"held": map[string]any{"type": "boolean"}, "request_id": map[string]any{"type": "string"}}}},
		{Name: "create_slot", Voice: true, Description: "create", Schema: map[string]any{"type": "object", "required": []string{"title"},
			"properties": map[string]any{"title": map[string]any{"type": "string"}, "apply": map[string]any{"type": "boolean"}, "acknowledge": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}}}},
		{Name: "set_config", Voice: false, Description: "admin only"},
	}
	r := NewRelay(config.NewStore(config.Defaults(), nil), config.NewSecretStore(config.Secrets{}, nil, nil), func() []engine.Command { return cmds }, "", nil)
	setup := r.setup(config.Defaults().Voice, "Agenda: test")
	b, _ := json.Marshal(setup)
	s := string(b)
	for _, banned := range []string{"request_id", "acknowledge", `"apply"`, "set_config", "additionalProperties"} {
		if strings.Contains(s, banned) {
			t.Errorf("setup must not contain %s: %s", banned, s)
		}
	}
	for _, want := range []string{`"model":"models/gemini-4-live"`, `"BLOCKING"`, `"BOOLEAN"`, `"voiceName":"Kore"`, `"responseModalities":["AUDIO"]`, "Agenda: test"} {
		if !strings.Contains(s, want) {
			t.Errorf("setup missing %s", want)
		}
	}
	decls := setup["tools"].([]map[string]any)[0]["functionDeclarations"].([]map[string]any)
	if _, has := decls[0]["parameters"]; has {
		t.Error("a tool without arguments must omit parameters")
	}
}
