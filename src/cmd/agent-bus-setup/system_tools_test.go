package main

import (
	"flag"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// fakeTool writes a script that leaves a marker when it runs.
func fakeTool(t *testing.T, dir, name, marker string) {
	t.Helper()
	script := "#!/bin/sh\necho ran > " + strconv.Quote(marker) + "\n"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

// Root setup never asks PATH for a program: a systemctl first on PATH is not
// run, and a tool missing from the system directories fails by its name.
func TestRootCommandsNeverSearchPath(t *testing.T) {
	dir := t.TempDir()
	onPath, system, empty := filepath.Join(dir, "path"), filepath.Join(dir, "system"), filepath.Join(dir, "empty")
	for _, d := range []string{onPath, system, empty} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	pathMarker, systemMarker := filepath.Join(dir, "path-ran"), filepath.Join(dir, "system-ran")
	fakeTool(t, onPath, "systemctl", pathMarker)
	fakeTool(t, system, "systemctl", systemMarker)
	t.Setenv("PATH", onPath)

	// The host's real systemctl is out of reach too: only empty is searched.
	withToolDirs(t, empty)
	err := run("systemctl", "daemon-reload")
	if err == nil || !strings.Contains(err.Error(), "systemctl is not in "+empty) {
		t.Fatalf("missing systemctl: error %v, want it named as not in %s", err, empty)
	}
	if out, err := commandOutput("systemctl", "show"); err == nil || !strings.Contains(err.Error(), "systemctl is not in") {
		t.Fatalf("commandOutput of a missing tool = %q, %v", out, err)
	}
	if err := systemCommand("systemctl", "is-active").Run(); err == nil || !strings.Contains(err.Error(), "systemctl is not in") {
		t.Fatalf("systemCommand of a missing tool: %v", err)
	}
	if _, err := os.Stat(pathMarker); err == nil {
		t.Fatal("setup ran the systemctl it found on PATH")
	}

	withToolDirs(t, empty, system)
	if err := run("systemctl", "daemon-reload"); err != nil {
		t.Fatalf("system systemctl: %v", err)
	}
	if _, err := os.Stat(systemMarker); err != nil {
		t.Fatal("setup did not run the systemctl in the system directories")
	}
	if _, err := os.Stat(pathMarker); err == nil {
		t.Fatal("setup ran the systemctl it found on PATH")
	}
}

func TestRootCommandsRefuseRelativePrograms(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, name := range []string{"./agent-busd", "bin/agent-busd", ""} {
		if _, err := commandPath(name); err == nil {
			t.Errorf("commandPath(%q) accepted a relative program", name)
		}
	}
	if p, err := commandPath("/opt/x/agent-busd"); err != nil || p != "/opt/x/agent-busd" {
		t.Errorf("an absolute program = %q, %v", p, err)
	}
}

// setupSources are the package's non-test files.
func setupSources(t *testing.T) map[string]*ast.File {
	t.Helper()
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	set := token.NewFileSet()
	files := map[string]*ast.File{}
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(set, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = f
	}
	return files
}

func literal(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	return s, err == nil
}

// No exec.Command names a bare program: os/exec would search PATH for it.
func TestSetupExecNamesNoBareProgram(t *testing.T) {
	for name, file := range setupSources(t) {
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkg, ok := sel.X.(*ast.Ident)
			if !ok || pkg.Name != "exec" {
				return true
			}
			arg := 0
			switch sel.Sel.Name {
			case "Command":
			case "CommandContext":
				arg = 1
			default:
				return true
			}
			if len(call.Args) > arg {
				if s, ok := literal(call.Args[arg]); ok && !filepath.IsAbs(s) {
					t.Errorf("%s: exec.%s(%q) searches PATH; use systemCommand or tool", name, sel.Sel.Name, s)
				}
			}
			return true
		})
	}
}

// darwinSystemTools are the programs macOS setup runs as root, where macOS
// itself installs them; every one is inside toolDirs.
var darwinSystemTools = map[string]string{
	"dscl":      "/usr/bin/dscl",
	"env":       "/usr/bin/env",
	"launchctl": "/bin/launchctl",
	"plutil":    "/usr/bin/plutil",
	"sudo":      "/usr/bin/sudo",
	"test":      "/bin/test",
}

// Every tool the macOS files name, through darwinCommand or tool, is in the
// list above, and every listed path is in setup's system directories.
func TestDarwinSetupToolsAreSystemTools(t *testing.T) {
	darwin := func(name string) bool {
		return strings.HasPrefix(name, "darwin") || strings.HasPrefix(name, "user_runner_launchd") ||
			name == "launchd_control.go" || name == "tls_access.go"
	}
	used := map[string]bool{}
	for name, file := range setupSources(t) {
		if !darwin(name) {
			continue
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			fn, ok := call.Fun.(*ast.Ident)
			if !ok {
				return true
			}
			arg := -1
			switch fn.Name {
			case "tool", "systemCommand", "commandOutput", "run":
				arg = 0
			case "darwinCommand", "runIn":
				arg = 1
			}
			if arg >= 0 && len(call.Args) > arg {
				if s, ok := literal(call.Args[arg]); ok && !filepath.IsAbs(s) {
					used[s] = true
				}
			}
			return true
		})
	}
	// tls_access.go picks runuser only on Linux.
	delete(used, "runuser")
	var missing []string
	for name := range used {
		if _, ok := darwinSystemTools[name]; !ok {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	if len(missing) != 0 {
		t.Errorf("macOS setup runs tools with no recorded system path: %v", missing)
	}
	for _, name := range []string{"sudo", "dscl", "plutil", "launchctl"} {
		if !used[name] {
			t.Errorf("the scan no longer sees %s; it would pass an empty file set", name)
		}
	}
	for name, path := range darwinSystemTools {
		dir, base := filepath.Split(path)
		inside := false
		for _, d := range realToolDirs {
			inside = inside || filepath.Clean(dir) == d
		}
		if !inside || base != name {
			t.Errorf("%s at %s is outside %v", name, path, realToolDirs)
		}
	}
}

// A relative --exec is named by its absolute path, so neither root nor
// systemd searches for the daemon.
func TestSetupNamesARelativeExecByItsAbsolutePath(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the systemd unit is Linux setup's")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	savedArgs, savedFlags, savedOut := os.Args, flag.CommandLine, os.Stdout
	t.Cleanup(func() { os.Args, flag.CommandLine, os.Stdout = savedArgs, savedFlags, savedOut })
	os.Args = []string{"agent-bus-setup", "--print-unit", "--owner", "fixture@h", "--exec", "bin/agent-busd", "--tls", "off"}
	flag.CommandLine = flag.NewFlagSet(os.Args[0], flag.ContinueOnError)
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = write
	err = setupFromUnit(filepath.Join(dir, "none.service"), filepath.Join(dir, "tls"), nil)
	write.Close()
	os.Stdout = savedOut
	unit, _ := io.ReadAll(read)
	if err != nil {
		t.Fatal(err)
	}
	if want := "ExecStart=" + filepath.Join(dir, "bin", "agent-busd") + " "; !strings.Contains(string(unit), want) {
		t.Fatalf("the unit does not start the daemon by its absolute path %q:\n%s", want, unit)
	}
}

// A program setup runs sees only the system PATH, whatever PATH setup has;
// the rest of the environment is kept. Asserted on the command, never run.
func TestSystemCommandChildrenSeeOnlyTheSystemPath(t *testing.T) {
	t.Setenv("PATH", "/home/installer/bin:/usr/bin")
	t.Setenv("AB_G2_KEPT", "kept")
	for _, name := range []string{"systemctl", "/opt/fixture/agent-busd"} {
		var paths []string
		kept := false
		for _, kv := range systemCommand(name, "--version").Env {
			if strings.HasPrefix(kv, "PATH=") {
				paths = append(paths, kv)
			}
			kept = kept || kv == "AB_G2_KEPT=kept"
		}
		if len(paths) != 1 || paths[0] != "PATH=/usr/bin:/bin:/usr/sbin:/sbin" || !kept {
			t.Errorf("%s runs with PATH %v (other variables kept: %v), want only the system PATH", name, paths, kept)
		}
	}
}
