package main

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/api"
)

// realToolDirs are the host's system directories. No test may resolve a
// program there: setup's tests would otherwise run the real systemctl,
// launchctl or sudo as whoever runs them.
var realToolDirs = []string{"/usr/bin", "/bin", "/usr/sbin", "/sbin"}

// testToolDirs is the empty directory TestMain gives every test.
var testToolDirs []string

func TestMain(m *testing.M) {
	api.BlockHostSocketsForTests() // setup asks the node's daemon; a test's own one never listens there
	empty, err := os.MkdirTemp("", "setup-tools-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	toolDirs = []string{empty}
	testToolDirs = toolDirs
	// Even an escape to a real sudo must not prompt: setup's sudo calls pass
	// -n, and no askpass helper is offered.
	_ = os.Setenv("SUDO_ASKPASS", "")
	// The faces ask the real lsof by its absolute path; a face test sets its
	// own answer.
	darwinPortHeld = func(int) (bool, error) { return false, errors.New("a test reached the host's lsof") }
	// Terminal tools bypass toolDirs too. Model a Mac with no terminal tools
	// so a missing fixture fails here on Linux as well as on macOS.
	darwinUserTerminalOps = func() terminalOps {
		return terminalOps{
			goos: "darwin",
			lookPath: func(string) (string, error) {
				return "", os.ErrNotExist
			},
			applications: empty,
			warnings:     os.Stderr,
			fetch: func(_ context.Context, url, _ string) error {
				panic("unexpected terminal-tool fetch in setup test: " + url + "; install a fake terminalOps")
			},
			run: func(_ context.Context, name string, _ ...string) ([]byte, error) {
				panic("unexpected terminal-tool command in setup test: " + name + "; install a fake terminalOps")
			},
		}
	}
	code := m.Run()
	_ = os.RemoveAll(empty)
	os.Exit(code)
}

// realToolDir reports whether dir is, or resolves to, a host system directory.
func realToolDir(dir string) bool {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		resolved = dir
	}
	for _, real := range realToolDirs {
		r, err := filepath.EvalSymlinks(real)
		if err != nil {
			r = real
		}
		if filepath.Clean(dir) == real || resolved == r {
			return true
		}
	}
	return false
}

// withToolDirs is the only way a test points setup at its own fake tools.
// It fails the test before anything runs if a directory is a real one.
func withToolDirs(t *testing.T, dirs ...string) {
	t.Helper()
	for _, dir := range dirs {
		if realToolDir(dir) {
			t.Fatalf("test tool directory %s is a host system directory", dir)
		}
	}
	was := toolDirs
	toolDirs = dirs
	t.Cleanup(func() { toolDirs = was })
}

// fakeLdd puts an ldd in dir that reports one library, itself, so a unit's
// ExecPaths gets a real library path without the host's ldd.
func fakeLdd(t *testing.T, dir string) {
	t.Helper()
	script := "#!/bin/sh\nprintf '\\tlibfake.so.1 => %s (0x0000)\\n' \"$0\"\n"
	if err := os.WriteFile(filepath.Join(dir, "ldd"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

// Proof that the default reaches no real program: it asserts on the resolved
// path and never executes anything.
func TestSetupTestsResolveNoHostSystemTool(t *testing.T) {
	if len(toolDirs) != 1 || len(testToolDirs) != 1 || toolDirs[0] != testToolDirs[0] {
		t.Fatalf("toolDirs = %v, want TestMain's empty directory %v", toolDirs, testToolDirs)
	}
	for _, dir := range toolDirs {
		if realToolDir(dir) {
			t.Fatalf("tests resolve tools in the host directory %s", dir)
		}
	}
	for _, name := range []string{"systemctl", "launchctl", "sudo", "runuser", "useradd", "chown", "dscl", "plutil", "ldd"} {
		if p, err := commandPath(name); err == nil {
			t.Errorf("%s resolves to %s; a test could run it", name, p)
		}
		if p := tool(name); realToolDir(filepath.Dir(p)) {
			t.Errorf("tool(%s) = %s, a host system program", name, p)
		}
	}
}

// Programs setup runs by absolute path bypass toolDirs. Tests reach none of
// them: the entry points that run them are never called from a test, and a
// test that builds a real install host replaces its exec.
func TestSetupTestsAvoidAbsoluteHostPrograms(t *testing.T) {
	banned := map[string]string{
		"darwinUpgradeCommand":       "/usr/bin/sudo --version probe, /usr/bin/dscl",
		"darwinProgramVersion":       "/usr/bin/sudo --version probe",
		"loadedDarwinUpgradeRunners": "/usr/bin/dscl",
		"darwinUpgradeAccounts":      "/usr/bin/dscl",
		"setupMacPrerequisites":      "/usr/bin/sudo through the install host",
		"upgradeBundle":              "/usr/bin/sudo through the install host",
	}
	names, err := filepath.Glob("*_test.go")
	if err != nil {
		t.Fatal(err)
	}
	set := token.NewFileSet()
	for _, name := range names {
		file, err := parser.ParseFile(set, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			buildsHost, replacesExec := false, false
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.CallExpr:
					if id, ok := n.Fun.(*ast.Ident); ok {
						if why, bad := banned[id.Name]; bad {
							t.Errorf("%s: %s calls %s, which runs %s", set.Position(n.Pos()), fn.Name.Name, id.Name, why)
						}
						buildsHost = buildsHost || id.Name == "newSetupInstallHost"
						// darwinSetup installs and probes unless it only prints
						// its job or dry-runs: printJob and dry are arguments 6, 7.
						if id.Name == "darwinSetup" || id.Name == "darwinSetupWithRunner" {
							safe := false
							for _, i := range []int{6, 7} {
								if i < len(n.Args) {
									if b, ok := n.Args[i].(*ast.Ident); ok && b.Name == "true" {
										safe = true
									}
								}
							}
							if !safe {
								t.Errorf("%s: %s calls %s without a literal true printJob or dry", set.Position(n.Pos()), fn.Name.Name, id.Name)
							}
						}
					}
				case *ast.AssignStmt:
					for _, lhs := range n.Lhs {
						if sel, ok := lhs.(*ast.SelectorExpr); ok && sel.Sel.Name == "exec" {
							replacesExec = true
						}
					}
				}
				return true
			})
			if buildsHost && !replacesExec && !strings.HasPrefix(fn.Name.Name, "TestSetupTestsAvoid") {
				t.Errorf("%s: %s builds a real install host without replacing its exec", name, fn.Name.Name)
			}
		}
	}
	if held, err := darwinPortHeld(1); held || err == nil {
		t.Errorf("the default port probe would run the host's lsof")
	}
	if os.Getenv("SUDO_ASKPASS") != "" {
		t.Errorf("SUDO_ASKPASS is set")
	}
}
