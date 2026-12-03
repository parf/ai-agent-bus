//go:build !linux

package askaiexec

import (
	"context"
	"errors"
)

// Launch requires the Linux isolation described in Plans/R1.1/ai-setup.md.
func Launch(context.Context, Options) (*Process, error) {
	return nil, errors.New("Ask AI isolation requires Linux Bubblewrap; macOS confinement is pending Q424 (Plans/R1.1/QUESTIONS.md#Q424)")
}

// MaybeRunHelper is called before argument handling in the runner's main.
func MaybeRunHelper() bool { return false }
