package askaiexec

import "context"

// Launch starts a detached, unconfined tmux session as the person. Cancel
// ctx to stop the session.
func Launch(ctx context.Context, opts Options) (*Process, error) {
	return launchUnconfined(ctx, opts)
}

// MaybeRunHelper is called before argument handling in the runner's main.
// The macOS session has no helper process.
func MaybeRunHelper() bool { return false }
