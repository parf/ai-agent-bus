package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const glibcCheck = "../../check-linux-glibc.sh"

func TestLinuxStagedELFGlibcFloor(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("build native ELF fixtures on Linux")
	}
	for _, tc := range []struct {
		version string
		file    string
		refuse  bool
	}{
		{"2.17", "agent-bus-ts", false},
		{"2.34", "agent-busd", false},
		{"2.39", "agent-bus-setup", false},
		{"2.4", "older libc", false},
		{"2.40", "agent-bus-ts", true},
		{"2.100", "agents/fixture/lib native.so", true},
		{"2.39.1", "agent-bus", true},
	} {
		t.Run(tc.version, func(t *testing.T) {
			stage := t.TempDir()
			file := filepath.Join(stage, tc.file)
			buildELFWithVersionNeed(t, file, "GLIBC_"+tc.version)
			cmd := exec.Command("bash", glibcCheck, stage)
			got, err := cmd.CombinedOutput()
			if tc.refuse {
				want := file + " requires GLIBC_" + tc.version
				if err == nil || !strings.Contains(string(got), want) {
					t.Fatalf("staged ELF must be refused with %q: %v\n%s", want, err, got)
				}
			} else if err != nil {
				t.Fatalf("staged ELF needing GLIBC_%s was refused: %v\n%s", tc.version, err, got)
			}
		})
	}
}

func TestLinuxGlibcCheckUsesNeedsAndSkipsNonELF(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("build native ELF fixtures on Linux")
	}
	stage := t.TempDir()
	// An ELF exporting a version does not necessarily need that version.
	provider := buildELFWithVersionNeed(t, filepath.Join(t.TempDir(), "consumer"), "GLIBC_9.99")
	data, err := os.ReadFile(provider)
	if err != nil {
		t.Fatal(err)
	}
	writeBuildFixture(t, filepath.Join(stage, "provider.so"), data, 0600)
	writeBuildFixture(t, filepath.Join(stage, "readme.txt"), []byte("GLIBC_9.99"), 0600)
	writeBuildFixture(t, filepath.Join(stage, "binary-data"), []byte{0, 0x7f, 'E', 'L', 'F'}, 0600)
	if got, err := exec.Command("bash", glibcCheck, stage).CombinedOutput(); err != nil {
		t.Fatalf("found a need in an export or non-ELF data: %v\n%s", err, got)
	}
}

func TestLinuxGlibcCheckRefusesMissingReadelf(t *testing.T) {
	cmd := exec.Command("/bin/bash", glibcCheck, t.TempDir())
	cmd.Env = append(os.Environ(), "PATH="+t.TempDir())
	got, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(got), "require readelf (GNU binutils)") {
		t.Fatalf("missing readelf did not produce the named refusal: %v\n%s", err, got)
	}
}

// Link a consumer against a fixture library that exports the requested
// version. Neither binary links against the host libc or executes.
func buildELFWithVersionNeed(t *testing.T, output, version string) string {
	t.Helper()
	dir := t.TempDir()
	writeBuildFixture(t, filepath.Join(dir, "provider.c"), []byte("int fixture(void) { return 7; }\n"), 0600)
	writeBuildFixture(t, filepath.Join(dir, "consumer.c"), []byte("extern int fixture(void); int probe(void) { return fixture(); }\n"), 0600)
	writeBuildFixture(t, filepath.Join(dir, "versions"), []byte(version+" { global: fixture; local: *; };\n"), 0600)
	if err := os.MkdirAll(filepath.Dir(output), 0700); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"-Wl,--version-script=versions", "provider.c", "-o", "libfixture.so"},
		{"consumer.c", "-L.", "-lfixture", "-o", output},
	} {
		cmd := exec.Command("cc", append([]string{"-nostdlib", "-shared", "-fPIC"}, args...)...)
		cmd.Dir = dir
		if got, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("link ELF fixture %s: %v\n%s", version, err, got)
		}
	}
	if err := os.Chmod(output, 0600); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "libfixture.so")
}
