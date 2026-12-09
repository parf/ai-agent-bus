package agentmeta

import (
	"encoding/json"
	"strings"
)

// HasMCPTools recognizes a nonempty MCP tools/list result. Only the
// description is inspected here, never the actions it advertises.
func HasMCPTools(body string) bool {
	var result map[string]json.RawMessage
	if json.Unmarshal([]byte(body), &result) != nil ||
		!mcpOptional[string](result["nextCursor"]) ||
		!mcpOptional[map[string]json.RawMessage](result["_meta"]) {
		return false
	}
	var tools []map[string]json.RawMessage
	if json.Unmarshal(result["tools"], &tools) != nil || len(tools) == 0 {
		return false
	}
	names := make(map[string]bool, len(tools))
	for _, tool := range tools {
		var name string
		if json.Unmarshal(tool["name"], &name) != nil || strings.TrimSpace(name) == "" ||
			names[name] || !mcpObjectSchema(tool["inputSchema"]) ||
			(len(tool["outputSchema"]) > 0 && !mcpObjectSchema(tool["outputSchema"])) ||
			!mcpOptional[string](tool["title"]) || !mcpOptional[string](tool["description"]) ||
			!mcpOptional[map[string]json.RawMessage](tool["_meta"]) ||
			!mcpAnnotations(tool["annotations"]) || !mcpToolExtras(tool) {
			return false
		}
		names[name] = true
	}
	return true
}

func mcpOptional[T any](raw json.RawMessage) bool {
	if len(raw) == 0 {
		return true
	}
	if string(raw) == "null" {
		return false
	}
	var value T
	return json.Unmarshal(raw, &value) == nil
}

func mcpObjectSchema(raw json.RawMessage) bool {
	var schema map[string]json.RawMessage
	var typ string
	if json.Unmarshal(raw, &schema) != nil || json.Unmarshal(schema["type"], &typ) != nil || typ != "object" {
		return false
	}
	if len(schema["properties"]) > 0 {
		var properties map[string]map[string]json.RawMessage
		if json.Unmarshal(schema["properties"], &properties) != nil || properties == nil {
			return false
		}
		for _, property := range properties {
			if property == nil {
				return false
			}
		}
	}
	return mcpStrings(schema["required"])
}

func mcpStrings(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return true
	}
	var values []*string
	if json.Unmarshal(raw, &values) != nil || values == nil {
		return false
	}
	for _, v := range values {
		if v == nil {
			return false
		}
	}
	return true
}

func mcpAnnotations(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return true
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil || !mcpOptional[string](fields["title"]) {
		return false
	}
	for _, key := range []string{"readOnlyHint", "destructiveHint", "idempotentHint", "openWorldHint"} {
		if !mcpOptional[bool](fields[key]) {
			return false
		}
	}
	return true
}

func mcpToolExtras(tool map[string]json.RawMessage) bool {
	if raw := tool["execution"]; len(raw) > 0 {
		var execution map[string]json.RawMessage
		if json.Unmarshal(raw, &execution) != nil || execution == nil {
			return false
		}
		if task := execution["taskSupport"]; len(task) > 0 {
			var value string
			if json.Unmarshal(task, &value) != nil || (value != "required" && value != "optional" && value != "forbidden") {
				return false
			}
		}
	}
	if raw := tool["icons"]; len(raw) > 0 {
		var icons []map[string]json.RawMessage
		if json.Unmarshal(raw, &icons) != nil || icons == nil {
			return false
		}
		for _, icon := range icons {
			if len(icon["src"]) == 0 || !mcpOptional[string](icon["src"]) ||
				!mcpOptional[string](icon["mimeType"]) {
				return false
			}
			if !mcpStrings(icon["sizes"]) {
				return false
			}
			if theme := icon["theme"]; len(theme) > 0 {
				var value string
				if json.Unmarshal(theme, &value) != nil || (value != "light" && value != "dark") {
					return false
				}
			}
		}
	}
	return true
}
