package effectschema

func MacApproval() map[string]any {
	return map[string]any{"name": "macos_approval", "description": "GPTAdmin Approval: status, set_mode (always asks locally), or run with reason and absolute argv as root through the owner queue. Never supply passwords.", "inputSchema": map[string]any{"type": "object", "additionalProperties": false, "required": []string{"action"}, "properties": map[string]any{
		"action": map[string]any{"type": "string", "enum": []string{"status", "set_mode", "run"}},
		"mode":   map[string]any{"type": "string", "enum": []string{"manual", "automatic"}},
		"reason": map[string]any{"type": "string", "minLength": 1},
		"argv":   map[string]any{"type": "array", "minItems": 1, "maxItems": 256, "items": map[string]any{"type": "string"}},
	}}}
}
