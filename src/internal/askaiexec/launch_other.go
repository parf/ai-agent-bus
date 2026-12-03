//go:build !linux && !darwin

package askaiexec

import (
	"context"
	"errors"
)

// Launch has a Linux arm, confined, and a macOS arm, unconfined (RD194).
func Launch(context.Context, Options) (*Process, error) {
	return nil, errors.New("Ask AI sessions run on Linux and macOS only")
}

// MaybeRunHelper is called before argument handling in the runner's main.
func MaybeRunHelper() bool { return false }
