package agentmeta

import "testing"

func TestHasMCPToolsRequiresAValidNonemptyList(t *testing.T) {
	const tool = `{"name":"read","description":"Read facts","inputSchema":{"type":"object","properties":{"limit":{"type":"integer"}},"required":["limit"]}}`
	for _, tc := range []struct {
		name, answer string
		valid        bool
	}{
		{"tool with input", `{"tools":[` + tool + `]}`, true},
		{"tool without arguments", `{"tools":[{"name":"status","inputSchema":{"type":"object"}}]}`, true},
		{"empty", `{"tools":[]}`, false},
		{"unknown ask", "unsupported: mcp", false},
		{"wrong JSON key case", `{"Tools":[` + tool + `]}`, false},
		{"wrong schema key case", `{"tools":[{"name":"read","inputSchema":{"Type":"object"}}]}`, false},
		{"bad icon", `{"tools":[{"name":"read","inputSchema":{"type":"object"},"icons":[{"src":null}]}]}`, false},
		{"bad execution mode", `{"tools":[{"name":"read","inputSchema":{"type":"object"},"execution":{"taskSupport":"wrong"}}]}`, false},
		{"no tools key", `{}`, false},
		{"malformed JSON", `{"tools":[`, false},
		{"missing name", `{"tools":[{"inputSchema":{"type":"object"}}]}`, false},
		{"missing schema", `{"tools":[{"name":"read"}]}`, false},
		{"duplicate name", `{"tools":[` + tool + `,` + tool + `]}`, false},
		{"null property", `{"tools":[{"name":"read","inputSchema":{"type":"object","properties":{"limit":null}}}]}`, false},
		{"null required key", `{"tools":[{"name":"read","inputSchema":{"type":"object","required":[null]}}]}`, false},
		{"malformed output schema", `{"tools":[{"name":"read","inputSchema":{"type":"object"},"outputSchema":{"type":"array"}}]}`, false},
		{"invalid annotation", `{"tools":[{"name":"read","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":"yes"}}]}`, false},
		{"one invalid tool", `{"tools":[` + tool + `,null]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if valid := HasMCPTools(tc.answer); valid != tc.valid {
				t.Fatalf("valid = %t, want %t for %s", valid, tc.valid, tc.answer)
			}
		})
	}
}
