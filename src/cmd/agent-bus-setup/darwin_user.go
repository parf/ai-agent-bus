package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

const userLaunchLabel = "agent-busd.user"

func darwinUserSetup(fs *flag.FlagSet, owner, exe string, printJob, dry bool) error {
	if os.Geteuid() == 0 {
		return fmt.Errorf("run macOS user-local setup as the logged-in user, without sudo")
	}
	var unsupported string
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "user-local", "owner", "exec", "print-unit", "dry-run":
		default:
			unsupported = "--" + f.Name
		}
	})
	if unsupported != "" {
		return fmt.Errorf("%s is unavailable for a macOS user-local node", unsupported)
	}
	me, err := protocol.ParseName(owner)
	if err != nil {
		return fmt.Errorf("--owner: %w", err)
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return fmt.Errorf("macOS user-local setup needs an absolute home directory")
	}
	account, err := user.Current()
	if err != nil {
		return err
	}
	root := filepath.Join(home, ".agent-bus")
	pkg := packageLayout{root: root, bin: filepath.Join(root, "bin")}
	layout := darwinLayout{
		home:  filepath.Join(root, "state"),
		run:   filepath.Join(root, "run"),
		plist: filepath.Join(home, "Library", "LaunchAgents", userLaunchLabel+".plist"),
		label: userLaunchLabel,
	}
	socket := api.UserSocket(layout.run, account.Username)
	for _, path := range []string{socket, filepath.Join(layout.run, "bus.sock")} {
		if len(path) > 103 {
			return fmt.Errorf("macOS socket path is too long: %s", path)
		}
	}
	explicitExe := exe != ""
	if explicitExe {
		exe, err = filepath.Abs(exe)
		if err != nil {
			return err
		}
	} else {
		exe = filepath.Join(root, "current", "agent-busd")
	}
	job := layout.launchdJob(exe, "", me.String(), "")
	if printJob {
		fmt.Print(job)
		return nil
	}
	if dry {
		fmt.Printf("would install a private node for %s under %s\nwould load %s in the login session\nwould verify the daemon at %s\n", me, root, layout.plist, socket)
		return nil
	}

	if prior, err := os.ReadFile(layout.plist); err == nil && !bytes.Equal(prior, []byte(job)) {
		return fmt.Errorf("an existing LaunchAgent at %s uses different settings", layout.plist)
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	if !explicitExe {
		self, err := os.Executable()
		if err != nil {
			return err
		}
		bundle, err := checkBundle(filepath.Dir(self))
		if err != nil {
			return err
		}
		for _, path := range []string{root, pkg.bin, filepath.Join(root, "releases")} {
			if err := privateInstallDir(path); err != nil {
				return err
			}
		}
		if _, err := pkg.installBundle(bundle); err != nil {
			return fmt.Errorf("install package: %w", err)
		}
	}
	wantVersion, wantBuild, err := programVersion(exe)
	if err != nil {
		return err
	}
	for _, path := range []string{root, layout.home, filepath.Join(layout.home, "logs"), layout.run} {
		if err := privateInstallDir(path); err != nil {
			return err
		}
	}
	db := filepath.Join(layout.home, "agent-bus.db")
	if _, err := os.Stat(db); os.IsNotExist(err) {
		if err := darwinCommand(nil, exe, "--owner", me.String(), "--db", db, "--init"); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(layout.plist), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(layout.plist), ".agent-busd-*.plist")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, writeErr := tmp.WriteString(job)
	closeErr := tmp.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	if err := os.Rename(tmp.Name(), layout.plist); err != nil {
		return err
	}
	domain := fmt.Sprintf("gui/%d", os.Getuid())
	if err := exec.Command("/bin/launchctl", "print", domain+"/"+layout.label).Run(); err != nil {
		if err := darwinCommand(nil, "/bin/launchctl", "bootstrap", domain, layout.plist); err != nil {
			return fmt.Errorf("load the LaunchAgent from your macOS login session: %w", err)
		}
	}
	node, err := waitNodeIdentity(socket, wantVersion, wantBuild, 20*time.Second)
	if err != nil {
		return err
	}
	fmt.Printf("agent-busd %s (%s) runs in your login session, owned by %s\n", node.Version, node.Build, node.Owner)
	if !explicitExe {
		fmt.Println(`Check status: "$HOME/.agent-bus/bin/agent-bus" status`)
		fmt.Println(`Add commands to your PATH: export PATH="$HOME/.agent-bus/bin:$PATH"`)
	}
	return nil
}

func privateInstallDir(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s must be a real directory", path)
	}
	return os.Chmod(path, 0o700)
}
