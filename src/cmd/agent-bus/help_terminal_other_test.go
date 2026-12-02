//go:build !linux

package main

import (
	"context"
	"os/exec"
	"testing"
)

func runCLIWithPTY(t *testing.T, _ context.Context, _ *exec.Cmd) (string, error) {
	t.Helper()
	t.Skip("needs the Linux pseudo-terminal fixture")
	return "", nil
}
