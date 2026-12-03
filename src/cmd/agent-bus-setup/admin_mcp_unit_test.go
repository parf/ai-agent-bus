package main

import (
	"os"
	"slices"
	"strings"
	"testing"
)

// unitWalls is a unit's settings with comments and blank lines dropped, less
// what tells one process from another: its description, what it runs, where it
// listens and the web face's own runtime directory.
func unitWalls(text string) []string {
	var walls []string
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		key, value, _ := strings.Cut(l, "=")
		switch {
		case key == "Description", key == "ExecStart", key == "RuntimeDirectory", key == "RuntimeDirectoryMode":
			continue
		case key == "Environment" && (strings.HasPrefix(value, "AGENT_BUS_WEB_ADDR=") || strings.HasPrefix(value, "AGENT_BUS_ADMIN_MCP_ADDR=")):
			continue
		}
		walls = append(walls, l)
	}
	return walls
}

// The admin MCP runs as the web face's account inside the web face's walls
// (Plans/R1.1/admin-mcp.md#shape): every setting but the few that name the
// process is the same, so a wall added to one unit and not the other fails here.
func TestTheAdminMCPUnitKeepsTheWebFacesWalls(t *testing.T) {
	web, err := os.ReadFile("../../web/" + webUnitName)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := os.ReadFile("../../web/" + adminMCPUnitName)
	if err != nil {
		t.Fatal(err)
	}
	if w, a := unitWalls(string(web)), unitWalls(string(admin)); !slices.Equal(w, a) {
		for _, l := range w {
			if !slices.Contains(a, l) {
				t.Errorf("the admin MCP unit lacks the web face's %q", l)
			}
		}
		for _, l := range a {
			if !slices.Contains(w, l) {
				t.Errorf("the admin MCP unit has %q, which the web face does not", l)
			}
		}
		if !t.Failed() {
			t.Error("the two units hold the same walls in another order")
		}
	}
	for _, want := range []string{
		"ExecStart=/usr/bin/bun run @ROOT@/ts-main.ts admin-mcp",
		"Environment=AGENT_BUS_ADMIN_MCP_ADDR=127.0.0.1:6782",
		"Environment=AGENT_BUS_ADDR=/run/agent-bus/bus.sock",
		"IPAddressAllow=localhost",
	} {
		if !strings.Contains(string(admin), "\n"+want+"\n") {
			t.Errorf("the admin MCP unit lacks %q", want)
		}
	}
}
