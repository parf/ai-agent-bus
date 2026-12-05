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
		if missingLaunchdDomain(args[0], exited.ExitCode(), diagnostic) {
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

// missingLaunchdDomain is print's answer for a domain that does not exist,
// such as gui/<uid> of a user with no login session. macOS words it either
// way; any other 125 is a real failure.
func missingLaunchdDomain(verb string, code int, diagnostic string) bool {
	return verb == "print" && code == 125 &&
		(strings.Contains(diagnostic, "Could not find domain for") || strings.Contains(diagnostic, "Could not print domain"))
}

func missingLaunchdTarget(verb string, code int, diagnostic string) bool {
	switch verb {
	case "print":
		return code == int(syscall.ESRCH) ||
			(code == 113 && strings.Contains(diagnostic, "Could not find service")) ||
			missingLaunchdDomain(verb, code, diagnostic)
	case "bootout":
		return code == int(syscall.ESRCH) || code == 113
	default:
		return false
	}
}
