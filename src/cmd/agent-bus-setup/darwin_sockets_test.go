package main

import (
	"os"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/api"
)

func TestDarwinLaunchdJobSeedsTheInstallersLocalAccount(t *testing.T) {
	layout, _ := fakeDarwin(t)
	layout.login = "mac-login"
	job := layout.launchdJob("/x/agent-busd", "127.0.0.1:6767", "owner@host", "")
	if !strings.Contains(job, "<string>--user</string>\n\t\t<string>mac-login=owner@host</string>") {
		t.Fatalf("launchd job did not seed the installer's mapping:\n%s", job)
	}
	if !strings.Contains(job, "<string>"+layout.account+"</string>") {
		t.Fatalf("launchd job lost daemon account %s", layout.account)
	}
}

func TestDarwinSetupNamesTheInstallersSocket(t *testing.T) {
	layout := darwinLayout{account: "_agentbusd", login: "mac-login", run: shortSocketDir(t)}
	path := api.UserSocket(layout.run, layout.login)
	if hint := layout.socketHint(); !strings.Contains(hint, "account map") || strings.Contains(hint, "Your account socket is") {
		t.Fatalf("setup advertised an absent socket: %q", hint)
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if hint := layout.socketHint(); strings.Contains(hint, "Your account socket is") {
		t.Fatalf("setup advertised a regular file as a socket: %q", hint)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	listener, err := listenTestUnix(t, path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if hint := layout.socketHint(); !strings.Contains(hint, path) || !strings.Contains(hint, "agent-bus status") {
		t.Errorf("setup hint = %q, want login socket and status command", hint)
	}
}
