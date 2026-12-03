package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestCheckoutBuildWritesExecutableModeRegardlessOfUmask(t *testing.T) {
	src := t.TempDir()
	build, err := os.ReadFile("../../build.sh")
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string][]byte{
		"build.sh":                   build,
		"go.mod":                     []byte("module buildmode.test\n"),
		"cmd/fixture-cli/main.go":    []byte("package main\nfunc main() {}\n"),
		"cmd/fixture-daemon/main.go": []byte("package main\nfunc main() {}\n"),
	} {
		path := filepath.Join(src, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, content, 0600); err != nil {
			t.Fatal(err)
		}
	}

	buildWithMask := func(t *testing.T, programs string) {
		t.Helper()
		cmd := exec.Command("bash", "-c", `umask 077; exec bash "$1"`, "build-mode", filepath.Join(src, "build.sh"))
		cmd.Env = append(os.Environ(), "PROGRAMS="+programs, "GOWORK=off", "GOFLAGS=", "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build.sh under umask 077: %v\n%s", err, out)
		}
	}
	checkMode := func(t *testing.T, name string, want os.FileMode) {
		t.Helper()
		info, err := os.Stat(filepath.Join(src, name))
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s after build.sh with umask 077 has mode %04o, want %04o", name, got, want)
		}
	}
	t.Run("fresh", func(t *testing.T) {
		buildWithMask(t, "")
		checkMode(t, "fixture-daemon", 0755)
		checkMode(t, "fixture-cli", 0755)
	})
	t.Run("selective rebuild", func(t *testing.T) {
		for _, name := range []string{"fixture-daemon", "fixture-cli"} {
			if err := os.Chmod(filepath.Join(src, name), 0700); err != nil {
				t.Fatal(err)
			}
		}
		buildWithMask(t, "./cmd/fixture-daemon")
		checkMode(t, "fixture-daemon", 0755)
		checkMode(t, "fixture-cli", 0700)
	})
}
