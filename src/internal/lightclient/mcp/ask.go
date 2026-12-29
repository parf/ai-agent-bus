package mcp

import "context"

// ReplyChannel has only a reply tool. Nothing in the agent catalogue,
// including a way to read an inbox, is exposed to an Ask AI question.
func ReplyChannel(instructions string, reply func(Args) Result) *Server {
	s, _ := New(Options{})
	s.hello["instructions"] = instructions
	s.tools["reply"] = Tool{Name: "reply", Call: func(_ context.Context, a Args) (Result, error) { return reply(a), nil }}
	s.listing = encode(map[string]any{"tools": []any{map[string]any{
		"name": "reply", "description": "Show the complete answer to the current Ask AI question in the Web Face.",
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{
			"reply_id": map[string]string{"type": "string"}, "text": map[string]string{"type": "string"}},
			"required": []string{"reply_id", "text"}},
	}}})
	return s
}
