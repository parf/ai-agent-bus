package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"
)

// The clean Mac install sets up its installer's desktop runner
// (Plans/R1.1/macos.md#slices-and-acceptance, slice 2) through the same
// provisioner and checks as `--runner install --user-runner --for <login>`.
// The installer is only ever a login sudo names by both name and id, never a
// guess: root itself, or a SUDO_USER that does not resolve to that ordinary
// login, gets no runner and a note.

// darwinProvisionRunner is the provisioner; tests record its calls.
var darwinProvisionRunner = darwinUserRunnerVerb

// verifiedInvoker is the ordinary login that ran setup through sudo:
// SUDO_USER and SUDO_UID must both be set and name the same account, with a
// login id. Otherwise "" and why.
func verifiedInvoker() (string, string) {
	name, uid := os.Getenv("SUDO_USER"), os.Getenv("SUDO_UID")
	if name == "" || uid == "" {
		return "", "setup was not run through sudo from a login"
	}
	u, err := darwinLookupUser(name)
	if err != nil {
		return "", fmt.Sprintf("sudo's login %s could not be looked up: %v", name, err)
	}
	id, err := strconv.Atoi(uid)
	if err != nil || u.Uid != uid || u.Username != name || id < 501 {
		return "", fmt.Sprintf("sudo's login %s (id %s) is not an ordinary macOS login", name, uid)
	}
	return name, ""
}

func desktopRunnerStep() string {
	login, why := verifiedInvoker()
	if login == "" {
		return "set up no desktop runner: " + why + "; a login adds its own with --runner install --user-runner --for <login>"
	}
	return fmt.Sprintf("set up %s's desktop runner, as --runner install --user-runner --for %s does", login, login)
}

// provisionDesktopRunner runs after the daemon is up. A refusal, such as a
// login not mapped to a bus User of its name, is named and leaves the
// daemon, the faces and the CLI as they are.
func provisionDesktopRunner() error {
	login, why := verifiedInvoker()
	if login == "" {
		fmt.Printf("No desktop runner was set up: %s. A login adds its own: sudo agent-bus-setup --runner install --user-runner --for <login>\n", why)
		return nil
	}
	if err := darwinProvisionRunner("install", login, false, false); err != nil {
		return fmt.Errorf("the daemon runs and the CLI works, but %s's desktop runner was not set up: %w; to set it up: %s", login, err, userRunnerInstallLine(login))
	}
	fmt.Printf("%s's desktop runner starts in their next desktop login, or now if they are logged in\n", login)
	return nil
}

// ensureDesktopRunner, after a system-wide upgrade, sets up the verified
// invoker's desktop runner exactly as an install does, only when its job is
// missing.
func ensureDesktopRunner() error {
	if login, _ := verifiedInvoker(); login != "" {
		if u, err := darwinUserRunnerFor(login, ""); err == nil {
			if _, err := os.Lstat(darwinRunnerJob{u: u}.path()); err == nil {
				return nil
			}
		}
	}
	return provisionDesktopRunner()
}

// darwinAfterDaemon puts what serves people beside a running daemon: the
// faces, then the installer's desktop runner. Each failure is named; one does
// not stop the other.
func (l darwinLayout) darwinAfterDaemon(exe string, explicitExe bool) error {
	return errors.Join(l.installFaces(exe, explicitExe, darwinFaceSet), provisionDesktopRunner())
}
