package main

import (
	"bytes"
	"errors"
	"testing"
)

// delegatedVerdict reads what the transient unit printed: only a unit that
// never started the test may skip; a test that started and crashed, or ended
// without passing, fails.
func delegatedVerdict(out []byte, err error) string {
	started := bytes.Contains(out, []byte("=== RUN"))
	switch {
	case !started && err != nil && unavailable(out):
		return "skip"
	case err == nil && bytes.Contains(out, []byte("--- PASS")) && !bytes.Contains(out, []byte("--- FAIL")):
		return "pass"
	case err != nil:
		return "exit failed"
	}
	return "no pass reported"
}

// unavailable is systemd-run saying there is no user manager to ask for a
// delegated unit, which is the one reason to skip.
func unavailable(out []byte) bool {
	for _, say := range []string{"Failed to connect to bus", "Failed to connect to user scope bus", "Failed to create bus connection", "Interactive authentication required", "Access denied"} {
		if bytes.Contains(out, []byte(say)) {
			return true
		}
	}
	return false
}

func TestDelegatedVerdictSkipsOnlyWhenTheUnitNeverRanTheTest(t *testing.T) {
	boom := errors.New("exit status 2")
	for _, tc := range []struct {
		out  string
		err  error
		want string
	}{
		{"Failed to connect to bus: No medium found\n", boom, "skip"},
		{"Failed to start transient service unit: Unit ab-stream-kill-123.service already exists.\n", boom, "exit failed"},
		{"Failed to start transient service unit: Interactive authentication required.\n", boom, "skip"},
		{"panic: boom\n", boom, "exit failed"}, // a helper that crashes before its test starts
		{"", boom, "exit failed"},
		{"fork/exec: no such file or directory\n", boom, "exit failed"},
		{"=== RUN   T\npanic: boom\n", boom, "exit failed"},
		{"=== RUN   T\n--- FAIL: T\n", boom, "exit failed"},
		{"=== RUN   T\n--- PASS: T\n", nil, "pass"},
		{"", nil, "no pass reported"},
		{"=== RUN   T\n", nil, "no pass reported"},
	} {
		if got := delegatedVerdict([]byte(tc.out), tc.err); got != tc.want {
			t.Errorf("output %q err %v: %q, want %q", tc.out, tc.err, got, tc.want)
		}
	}
}
