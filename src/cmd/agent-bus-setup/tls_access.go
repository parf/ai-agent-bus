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
	for _, name := range []string{tlsdir.CertFile, tlsdir.KeyFile, tlsdir.ChainFile} {
		path := filepath.Join(c.dir, name)
		if name == tlsdir.ChainFile {
			if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
				continue
			} else if err != nil {
				return err
			}
		}
		if err := readTLSAsDaemon(account, path); err != nil {
			return fmt.Errorf("cannot keep TLS: daemon account %q cannot read %s: %w", account, path, err)
		}
	}
	return nil
}
