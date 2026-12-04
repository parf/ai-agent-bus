package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/parf/ai-agent-bus/internal/tlsdir"
)

var readTLSAsDaemon = daemonTLSReadable

func daemonTLSReadable(account, path string) error {
	argv := daemonTLSReadArgv(runtime.GOOS, account, path)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LC_ALL=C"}
	return cmd.Run()
}

func daemonTLSReadArgv(platform, account, path string) []string {
	args := []string{tool("runuser"), "-u", account, "-g", account, "--"}
	if platform == "darwin" {
		args = []string{tool("sudo"), "-n", "-u", account, "-g", account, "--"}
	}
	return append(args, tool("test"), "-r", path)
}

// The daemon must be able to traverse the path and read the same files setup
// validated. Only the managed directory may be remoded before this check.
func (c *tlsChoice) checkDaemonAccess(account string) error {
	if !c.carried {
		return nil
	}
	return c.probeDaemonTLSAccess(account)
}

func (c *tlsChoice) probeDaemonTLSAccess(account string) error {
	paths, err := tlsReadPaths(c.dir)
	if err != nil {
		return err
	}
	for _, path := range paths {
		if err := readTLSAsDaemon(account, path); err != nil {
			return fmt.Errorf("cannot keep TLS: daemon account %q cannot read %s: %w", account, path, err)
		}
	}
	return nil
}

func tlsReadPaths(dir string) ([]string, error) {
	paths := []string{filepath.Join(dir, tlsdir.CertFile), filepath.Join(dir, tlsdir.KeyFile)}
	chain := filepath.Join(dir, tlsdir.ChainFile)
	if _, err := os.Stat(chain); err == nil {
		paths = append(paths, chain)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return paths, nil
}
