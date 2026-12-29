package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCheckoutBuildWritesExecutableModeRegardlessOfUmask(t *testing.T) {
	src := buildModeFixture(t)
	t.Run("fresh", func(t *testing.T) {
		buildUnderPrivateMask(t, src, "", "")
		checkBuildMode(t, src, "agent-busd", 0755)
		checkBuildMode(t, src, "agent-bus", 0755)
	})
	t.Run("selective rebuild", func(t *testing.T) {
		for _, name := range []string{"agent-busd", "agent-bus"} {
			if err := os.Chmod(filepath.Join(src, name), 0700); err != nil {
				t.Fatal(err)
			}
		}
		buildUnderPrivateMask(t, src, "./cmd/agent-busd", "")
		checkBuildMode(t, src, "agent-busd", 0755)
		checkBuildMode(t, src, "agent-bus", 0700)
	})
}

func TestCheckoutBuildRemovesGroupWriteOnlyInsideTheCheckout(t *testing.T) {
	src := buildModeFixture(t)
	checkout := filepath.Dir(src)
	parent := filepath.Dir(checkout)
	writeBuildFixture(t, filepath.Join(checkout, ".git"), []byte("gitdir: fixture\n"), 0600)
	launchers := filepath.Join(src, "launchers")
	if err := os.Mkdir(launchers, 0755); err != nil {
		t.Fatal(err)
	}
	writeBuildFixture(t, filepath.Join(launchers, "launcher.ts"), nil, 0o644)
	if err := os.Chmod(filepath.Join(launchers, "launcher.ts"), 0o664); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{parent, checkout, src, launchers} {
		if err := os.Chmod(dir, os.ModeSetgid|0o775); err != nil {
			t.Fatal(err)
		}
	}
	buildUnderPrivateMask(t, src, "./cmd/agent-busd", "")
	for _, dir := range []string{checkout, src, launchers} {
		checkBuildMode(t, dir, ".", os.ModeSetgid|0o755)
	}
	checkBuildMode(t, launchers, "launcher.ts", 0o644)
	checkBuildMode(t, parent, ".", os.ModeSetgid|0o775)
}

func TestCheckoutBuildDoesNotFollowLauncherSymlinks(t *testing.T) {
	for _, name := range []string{"launchers", "launchers/launcher.ts"} {
		t.Run(filepath.Base(name), func(t *testing.T) {
			src := buildModeFixture(t)
			writeBuildFixture(t, filepath.Join(src, "../.git"), []byte("gitdir: fixture\n"), 0600)
			link := filepath.Join(src, name)
			if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
				t.Fatal(err)
			}
			outside := t.TempDir()
			want := os.FileMode(0o775)
			if name != "launchers" {
				outside = filepath.Join(outside, "launcher.ts")
				writeBuildFixture(t, outside, nil, 0o644)
				want = 0o664
			}
			if err := os.Chmod(outside, want); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, link); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("bash", filepath.Join(src, "build.sh"))
			out, err := cmd.CombinedOutput()
			if err == nil || !bytes.Contains(out, []byte("checkout trust: refusing a symbolic link")) {
				t.Fatalf("the build did not refuse the launcher link: %v, %s", err, out)
			}
			checkBuildMode(t, filepath.Dir(outside), filepath.Base(outside), want)
		})
	}
}

func TestReleaseBuildWritesTraversableTreeRegardlessOfUmask(t *testing.T) {
	src := buildModeFixture(t)
	for name, content := range map[string]string{
		"../LICENSE.md":                           "test license\n",
		"../licenses/NOTICE.md":                   "test notices\n",
		"INSTALL.md":                              "test install\n",
		"INSTALL-linux.md":                        "test install\n",
		"INSTALL-macos-user.md":                   "test install\n",
		"INSTALL-macos.md":                        "test install\n",
		".claude-plugin/marketplace.json":         "{}\n",
		"internal/version/VERSION":                "1.0.0\n",
		"internal/capabilities/capabilities.json": "{}\n",
		"mcp/tags.ts":                             "export {};\n",
		"plugin/channel.ts":                       "export {};\n",
		"plugin/commands/ls.md":                   "test ls\n",
		"plugin/commands/send.md":                 "test send\n",
		"ts-main.ts":                              "console.log(JSON.stringify(process.argv.slice(2)));\n",
		"launchers/review-settings.json.dist":     "{}\n",
		"web/server.ts":                           "export {};\n",
		"web/pages/page.ts":                       "export {};\n",
		"web/agent-bus-web.service":               "ExecStart=/usr/bin/bun run @WEB_DIR@/server.ts\nExecPaths=/usr/bin/bun /usr/bin\n",
		"web/agent-bus-admin-mcp.service":         "ExecStart=/usr/bin/bun run @ROOT@/ts-main.ts admin-mcp\nExecPaths=/usr/bin/bun /usr/bin\n",
	} {
		writeBuildFixture(t, filepath.Join(src, name), []byte(content), 0600)
	}
	channel, err := os.ReadFile("../../launchers/agent-bus-mcp")
	if err != nil {
		t.Fatal(err)
	}
	writeBuildFixture(t, filepath.Join(src, "launchers/agent-bus-mcp"), channel, 0600)
	manifest, err := os.ReadFile("../../plugin/.claude-plugin/plugin.json")
	if err != nil {
		t.Fatal(err)
	}
	writeBuildFixture(t, filepath.Join(src, "plugin/.claude-plugin/plugin.json"), manifest, 0600)
	skills, err := filepath.Glob("../../plugin/skills/*/SKILL.md")
	if err != nil || len(skills) != 5 {
		t.Fatalf("expected five plugin skill sources, got %v: %v", skills, err)
	}
	for _, source := range skills {
		content, err := os.ReadFile(source)
		if err != nil {
			t.Fatal(err)
		}
		name, err := filepath.Rel("../..", source)
		if err != nil {
			t.Fatal(err)
		}
		writeBuildFixture(t, filepath.Join(src, name), content, 0600)
	}
	launchers := []string{"ab-claude", "ab-codex", "ab-opencode", "ab-agy"}
	for _, name := range launchers {
		writeBuildFixture(t, filepath.Join(src, "launchers", name), []byte("#!/bin/sh\nexit 0\n"), 0700)
	}
	writeBuildFixture(t, filepath.Join(src, "agent-bus-token"), []byte("#!/bin/sh\nexit 0\n"), 0700)
	writeBuildFixture(t, filepath.Join(src, "agents/package.sh"), []byte(`#!/bin/sh
set -eu
mkdir -p "$1/agents/fixture/support"
printf '1.0.0\n' > "$1/agents/VERSION"
`), 0700)

	parent := filepath.Dir(src)
	for _, dir := range []string{parent, filepath.Join(src, "web"), filepath.Join(src, "web", "pages")} {
		if err := os.Chmod(dir, os.ModeSetgid|0o775); err != nil {
			t.Fatal(err)
		}
	}
	output := filepath.Join(parent, "new", "a release") // its plugin starts from a path with a space
	buildUnderPrivateMask(t, src, "./cmd/agent-busd", output)
	checkBuildMode(t, parent, "new", 0755)
	checkBuildMode(t, parent, ".", os.ModeSetgid|0o775)

	for _, name := range []string{".", "agents", "agents/fixture", "agents/fixture/support", "launchers", "mcp", "internal", "internal/version", "internal/capabilities", ".claude-plugin",
		"plugin", "plugin/.claude-plugin", "plugin/commands", "licenses", "web", "web/pages"} {
		checkBuildMode(t, output, name, 0755)
	}
	for _, name := range append([]string{"agent-busd", "agent-bus-ts", "agent-bus-mcp", "agent-bus-token"}, launchers...) {
		checkBuildMode(t, output, name, 0755)
	}
	t.Run("channel starts the compiled face on the release PATH alone", func(t *testing.T) {
		cmd := exec.Command("/usr/bin/env", "PATH="+output, "agent-bus-mcp", "channel")
		cmd.Env = []string{}
		got, err := cmd.CombinedOutput()
		if err != nil || string(got) != "[\"mcp\",\"channel\"]\n" {
			t.Fatalf("channel could not start its sibling without Bun or /usr/local/bin: %v, %s", err, got)
		}
	})
	t.Run("the packaged plugin starts today's face, or the light client when marked", func(t *testing.T) {
		raw, err := os.ReadFile(filepath.Join(output, "plugin/.claude-plugin/plugin.json"))
		if err != nil {
			t.Fatal(err)
		}
		var plugin struct {
			MCPServers map[string]struct {
				Command string
				Args    []string
				Env     map[string]string
			}
		}
		if err := json.Unmarshal(raw, &plugin); err != nil {
			t.Fatal(err)
		}
		server := plugin.MCPServers["agent-bus"]
		if server.Env["AGENT_BUS_PUSH"] != "claude" || server.Env["AGENT_BUS_RUNTIME"] != "claude" {
			t.Errorf("its environment: %v", server.Env)
		}
		light := t.TempDir()
		writeBuildFixture(t, filepath.Join(light, "agent-bus"), []byte("#!/bin/sh\necho light \"$@\"\n"), 0700)
		for marked, want := range map[string]string{"AGENT_BUS_FACE=light": "light connector\n", "AGENT_BUS_FACE=": "[\"mcp\",\"channel\"]\n", "NOTHING=": "[\"mcp\",\"channel\"]\n"} {
			cmd := exec.Command("/bin/"+server.Command, server.Args...)
			cmd.Env = []string{"PATH=" + output + ":" + light, marked}
			if got, err := cmd.CombinedOutput(); err != nil || string(got) != want {
				t.Errorf("%s: %q, %v; want %q", marked, got, err, want)
			}
		}
	})
	for _, name := range []string{"agents/VERSION", "internal/version/VERSION", "internal/capabilities/capabilities.json", ".claude-plugin/marketplace.json",
		"plugin/.claude-plugin/plugin.json", "mcp/tags.ts", "plugin/channel.ts", "plugin/commands/ls.md",
		"plugin/commands/send.md", "launchers/review-settings.json.dist", "web/server.ts",
		"web/pages/page.ts", "web/agent-bus-web.service", "web/agent-bus-admin-mcp.service", "LICENSE.md", "licenses/NOTICE.md", "INSTALL.md",
		"INSTALL-linux.md", "INSTALL-macos-user.md", "INSTALL-macos.md"} {
		checkBuildMode(t, output, name, 0644)
	}
	for _, source := range skills {
		name, err := filepath.Rel("../..", source)
		if err != nil {
			t.Fatal(err)
		}
		want, err := os.ReadFile(source)
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(output, name))
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("packaged skill %s differs from its source: %v", name, err)
			continue
		}
		checkBuildMode(t, output, filepath.Dir(name), 0755)
		checkBuildMode(t, output, name, 0644)
	}
	t.Run("new child of an existing setgid package directory", func(t *testing.T) {
		dir := filepath.Join(output, "agents", "fixture")
		if err := os.Chmod(dir, os.ModeSetgid|0o775); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(dir, "support")); err != nil {
			t.Fatal(err)
		}
		buildUnderPrivateMask(t, src, "./cmd/agent-busd", output)
		checkBuildMode(t, dir, ".", os.ModeSetgid|0o775)
		checkBuildMode(t, dir, "support", 0755)
	})

	t.Run("Linux stage refuses an incompatible compiled face", func(t *testing.T) {
		if runtime.GOOS != "linux" {
			t.Skip("Linux staged build")
		}
		binary := filepath.Join(t.TempDir(), "compiled-face")
		buildELFWithVersionNeed(t, binary, "GLIBC_2.40")
		t.Setenv("FIXTURE_COMPILED_FACE", binary)
		writeBuildFixture(t, filepath.Join(src, "tools/bun"), []byte(`#!/bin/sh
set -eu
while [ "$1" != --outfile ]; do shift; done
cp "$FIXTURE_COMPILED_FACE" "$2"
`), 0700)

		got, err := privateMaskBuild(src, "./cmd/agent-busd", output).CombinedOutput()
		want := filepath.Join(output, "agent-bus-ts") + " requires GLIBC_2.40"
		if err == nil || !strings.Contains(string(got), want) {
			t.Fatalf("build.sh accepted the incompatible compiled face or failed for another reason: %v\n%s", err, got)
		}
	})

}

func buildModeFixture(t *testing.T) string {
	t.Helper()
	src := filepath.Join(t.TempDir(), "src")
	for _, name := range []string{"build.sh", "checkout-trust.sh", "check-linux-glibc.sh"} {
		body, err := os.ReadFile(filepath.Join("../..", name))
		if err != nil {
			t.Fatal(err)
		}
		writeBuildFixture(t, filepath.Join(src, name), body, 0600)
	}
	writeBuildFixture(t, filepath.Join(src, "mcp/server.ts"), nil, 0o644)
	writeBuildFixture(t, filepath.Join(src, "go.mod"), []byte("module buildmode.test\n"), 0600)
	for _, name := range []string{"agent-bus", "agent-busd"} {
		writeBuildFixture(t, filepath.Join(src, "cmd", name, "main.go"), []byte("package main\nfunc main() {}\n"), 0600)
	}
	// Keep the exact same link stamp so a selective rebuild can reuse the binary.
	writeBuildFixture(t, filepath.Join(src, "tools/date"), []byte("#!/bin/sh\nprintf '2026-12-03 12:00:00\\n'\n"), 0700)
	return src
}

func writeBuildFixture(t *testing.T, path string, data []byte, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, mode); err != nil {
		t.Fatal(err)
	}
}

func buildUnderPrivateMask(t *testing.T, src, programs, output string) {
	t.Helper()
	if out, err := privateMaskBuild(src, programs, output).CombinedOutput(); err != nil {
		t.Fatalf("build.sh under umask 077: %v\n%s", err, out)
	}
}

func privateMaskBuild(src, programs, output string) *exec.Cmd {
	args := []string{"-c", `umask 077; exec bash "$@"`, "build-mode", filepath.Join(src, "build.sh")}
	if output != "" {
		args = append(args, output)
	}
	cmd := exec.Command("bash", args...)
	cmd.Env = append(os.Environ(), "PROGRAMS="+programs, "GOWORK=off", "GOFLAGS=", "CGO_ENABLED=0", "BUN_TARGET=bun",
		"PATH="+filepath.Join(src, "tools")+string(os.PathListSeparator)+os.Getenv("PATH"))
	return cmd
}

func checkBuildMode(t *testing.T, root, name string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(filepath.Join(root, name))
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode() & (os.ModePerm | os.ModeSetgid); got != want {
		t.Errorf("%s has mode %v, want permissions %04o and setgid=%t", filepath.Join(root, name), got, want.Perm(), want&os.ModeSetgid != 0)
	}
}
