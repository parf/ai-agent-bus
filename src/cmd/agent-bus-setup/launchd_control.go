package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

const (
	launchdTimeout           = 30 * time.Second
	launchdPollDelay         = 250 * time.Millisecond
	launchdBootstrapDelay    = time.Second
	launchdBootstrapAttempts = 7
)

type launchdControl func(context.Context, ...string) error

var (
	errLaunchdAbsent = errors.New("launchd target is absent")
	// errLaunchdNoDomain is an absent target whose whole domain is missing:
	// a gui/<uid> domain exists only while that user has a login session.
	errLaunchdNoDomain = fmt.Errorf("launchd domain is absent: %w", errLaunchdAbsent)
	errLaunchdIO       = errors.New("launchctl bootstrap failed with error 5")
)

func launchdRetry(ctx context.Context, delay time.Duration) {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

// bootout can return before launchd has removed the job from the domain.
func unloadLaunchdJob(ctx context.Context, ctl launchdControl, target string) error {
	if err := ctl(ctx, "bootout", target); err != nil && !errors.Is(err, errLaunchdAbsent) {
		return err
	}
	for ctx.Err() == nil {
		err := ctl(ctx, "print", target)
		if ctx.Err() != nil {
			break
		}
		if errors.Is(err, errLaunchdAbsent) {
			return nil
		}
		if err != nil {
			return err
		}
		launchdRetry(ctx, launchdPollDelay)
	}
	return fmt.Errorf("launchd job %s did not go away after bootout", target)
}

// launchd can still refuse bootstrap with EIO briefly after print reports
// absence. Retry only that failure, with the same deadline as the unload.
func bootstrapLaunchdJob(ctx context.Context, ctl launchdControl, domain, plist string) error {
	for attempt := 1; attempt <= launchdBootstrapAttempts && ctx.Err() == nil; attempt++ {
		err := ctl(ctx, "bootstrap", domain, plist)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			break
		}
		if !errors.Is(err, errLaunchdIO) {
			return err
		}
		if attempt < launchdBootstrapAttempts {
			launchdRetry(ctx, launchdBootstrapDelay)
		}
	}
	return fmt.Errorf("launchd could not bootstrap %s in %s within the retry limit", plist, domain)
}

func runLaunchctl(ctx context.Context, argv, args []string) error {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LC_ALL=C"}
	// A child of launchctl or sudo may keep the output pipe open after the
	// timed-out command has been killed.
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	var exited *exec.ExitError
	if errors.As(err, &exited) {
		diagnostic := string(out)
		if missingLaunchdDomain(args, exited.ExitCode(), diagnostic) {
			return errLaunchdNoDomain
		}
		if missingLaunchdTarget(args[0], exited.ExitCode(), diagnostic) {
			return errLaunchdAbsent
		}
		if args[0] == "bootstrap" && (exited.ExitCode() == int(syscall.EIO) ||
			strings.HasPrefix(strings.TrimSpace(diagnostic), "Bootstrap failed: 5:")) {
			return fmt.Errorf("%w: %s", errLaunchdIO, strings.TrimSpace(diagnostic))
		}
	}
	return fmt.Errorf("launchctl %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
}

// missingLaunchdDomain is print's answer for a gui/<uid> domain, or a target
// in it, when that user has no login session: the domain does not exist.
// macOS words it one of two ways. Only a user's GUI domain comes and goes, so
// a system target never reads as absent this way, and any other 125 fails.
func missingLaunchdDomain(args []string, code int, diagnostic string) bool {
	if len(args) < 2 || args[0] != "print" || !strings.HasPrefix(args[1], "gui/") || code != 125 {
		return false
	}
	diagnostic = strings.TrimSpace(diagnostic)
	return diagnostic == "Could not print domain: 125: Domain does not support specified action" ||
		strings.HasPrefix(diagnostic, "Could not find domain for")
}

func missingLaunchdTarget(verb string, code int, diagnostic string) bool {
	switch verb {
	case "print":
		return code == int(syscall.ESRCH) ||
			(code == 113 && strings.Contains(diagnostic, "Could not find service"))
	case "bootout":
		return code == int(syscall.ESRCH) || code == 113
	default:
		return false
	}
}
