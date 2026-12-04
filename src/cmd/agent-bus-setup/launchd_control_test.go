package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestLaunchdWaitsForRemovalAndRetriesErrorFive(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var calls []string
	prints, bootstraps := 0, 0
	ctl := func(_ context.Context, args ...string) error {
		calls = append(calls, strings.Join(args, " "))
		switch args[0] {
		case "bootout":
			return nil
		case "print":
			prints++
			if prints < 2 {
				return nil
			}
			return errLaunchdAbsent
		case "bootstrap":
			bootstraps++
			if bootstraps < 3 {
				return errLaunchdIO
			}
			return nil
		default:
			return fmt.Errorf("unexpected launchctl call: %q", args)
		}
	}
	if err := unloadLaunchdJob(ctx, ctl, "system/agent-busd"); err != nil {
		t.Fatal(err)
	}
	if err := bootstrapLaunchdJob(ctx, ctl, "system", "/fixture/job.plist"); err != nil {
		t.Fatalf("launchd did not recover from two error-5 responses: %v", err)
	}
	want := []string{
		"bootout system/agent-busd",
		"print system/agent-busd",
		"print system/agent-busd",
		"bootstrap system /fixture/job.plist",
		"bootstrap system /fixture/job.plist",
		"bootstrap system /fixture/job.plist",
	}
	if !slices.Equal(calls, want) {
		t.Fatalf("launchctl calls = %q, want %q", calls, want)
	}
}

func TestLaunchdRefusesWhenRemovalExceedsItsDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	ctl := func(ctx context.Context, args ...string) error {
		if args[0] == "print" {
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	}
	const want = "launchd job system/agent-busd did not go away after bootout"
	if err := unloadLaunchdJob(ctx, ctl, "system/agent-busd"); err == nil || err.Error() != want {
		t.Fatalf("unload returned %v, want %q", err, want)
	}
}

func TestLaunchdDoesNotRetryOtherBootstrapErrors(t *testing.T) {
	calls := 0
	refused := errors.New("permission denied")
	err := bootstrapLaunchdJob(t.Context(), func(_ context.Context, args ...string) error {
		calls++
		return refused
	}, "system", "/fixture/job.plist")
	if !errors.Is(err, refused) || calls != 1 {
		t.Fatalf("bootstrap returned %v after %d calls, want the original refusal after one call", err, calls)
	}
}

func TestLaunchdRefusesAfterTheLastErrorFive(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	calls := 0
	err := bootstrapLaunchdJob(ctx, func(_ context.Context, args ...string) error {
		calls++
		return errLaunchdIO
	}, "system", "/fixture/job.plist")
	const want = "launchd could not bootstrap /fixture/job.plist in system within the retry limit"
	if err == nil || err.Error() != want || calls != launchdBootstrapAttempts {
		t.Fatalf("bootstrap returned %v after %d calls, want %q after %d", err, calls, want, launchdBootstrapAttempts)
	}
}

func TestLaunchctlRecognizesActualExitFiveOnBootstrap(t *testing.T) {
	for _, exitCode := range []int{1, 5} {
		command := fmt.Sprintf("echo 'Bootstrap failed: 5: Input/output error' >&2; exit %d", exitCode)
		argv := []string{"/bin/sh", "-c", command}
		for _, verb := range []string{"bootstrap", "bootout", "print"} {
			err := runLaunchctl(t.Context(), argv, []string{verb, "system"})
			if err == nil || errors.Is(err, errLaunchdIO) != (verb == "bootstrap") {
				t.Fatalf("launchctl %s (exit %d): did not distinguish bootstrap error 5 from other failures: %v", verb, exitCode, err)
			}
		}
	}
}
