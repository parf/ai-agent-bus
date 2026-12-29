package launcher

import "context"

// AskConfig is the runner's checked start. Program includes the interpreter
// when there is one. Env is for the terminal, ServerEnv for the server only.
// CodexArgs go on the App Server command, OpenCodeMCP under mcp.servers.
type AskConfig struct {
	Program, Env, ServerEnv, CodexArgs []string
	OpenCodeMCP                        map[string]any
	Dir, RunDir                        string
	Warn                               func(string)
}

// AskRuntime uses Open, New, Command, Down and Close as in an ordinary start.
// Open gets Place.State and Rebind but no session file or connector. Command
// gets non-nil empty settings. Ready waits for the terminal's conversation
// (20s context) and returns its real id. Ask returns once delivery completes
// and calls finish once on a whole answer or failure, possibly asynchronously.
// Stop is called only after Ask returns and only for the pending question.
type AskRuntime interface {
	Runtime
	Ready(ctx context.Context) (string, error)
	Ask(ctx context.Context, question Message, finish func(answer string, err error)) error
	Stop(ctx context.Context) error
	Compact(ctx context.Context) error
}

// AskNative runs an Ask AI start instead of an ordinary launcher start.
// Call from the runtime's Main when Asked() is true.
func AskNative(runtime string, makeRuntime func(AskConfig) AskRuntime) int {
	return 1
}
