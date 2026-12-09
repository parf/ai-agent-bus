package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Every launcher wrapper in src/launchers/ (ab-claude, ab-codex, ...) is named
// by every list that builds, packages, installs or checks a release: a launcher
// left out of one list ships without its command or is never linked.
func TestEveryPackagingListNamesEveryLauncher(t *testing.T) {
	wrappers, err := filepath.Glob("../../launchers/ab-*")
	if err != nil {
		t.Fatal(err)
	}
	var launchers []string
	for _, path := range wrappers {
		if filepath.Ext(path) == "" {
			launchers = append(launchers, filepath.Base(path))
		}
	}
	if !slices.Contains(launchers, "ab-agy") || !slices.Contains(launchers, "ab-claude") {
		t.Fatalf("launcher wrappers not found: %v", launchers)
	}

	// Each list: a file under the repository and a pattern for the lines that
	// hold it; every matching line must name each launcher once more, as a word.
	lists := []struct {
		file, line string
		want       int // lines expected to match
	}{
		{"src/build.sh", `install -m 0755 launchers/ab-claude `, 1},
		{"src/package.sh", `^  launchers/ab-claude `, 1},
		{"src/release.sh", `^launchers=\(`, 1},
		{"src/git-install.sh", `^launchers=\(`, 1},
		{"install.sh", `^client_links=|^client_files=|for p in ab-claude `, 3},
		{"src/npm/pack.py", `bins = \['agent-bus'`, 1},
		{"src/npm/launch.cjs", `const clientCommand = \[`, 1},
		{"src/npm/check.py", `for program in \('agent-bus-mcp'`, 1},
		{"src/acceptance/fresh-install-container.sh", `^for command in .*ab-claude`, 2},
		{"src/acceptance/mac2-install-check.py", `\('ab-claude', `, 2},
	}
	for _, list := range lists {
		data, err := os.ReadFile(filepath.Join("../../..", list.file))
		if err != nil {
			t.Fatal(err)
		}
		re := regexp.MustCompile(list.line)
		matched := 0
		for _, line := range strings.Split(string(data), "\n") {
			if !re.MatchString(line) {
				continue
			}
			matched++
			for _, name := range launchers {
				if !regexp.MustCompile(`(^|[^\w-])` + regexp.QuoteMeta(name) + `($|[^\w-])`).MatchString(line) {
					t.Errorf("%s: %q does not name %s", list.file, strings.TrimSpace(line), name)
				}
			}
		}
		if matched != list.want {
			t.Errorf("%s: %d lines match %q, want %d", list.file, matched, list.line, list.want)
		}
	}
	build, err := os.ReadFile("../../build.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range launchers {
		if !strings.Contains(string(build), `ln -sf launchers/`+name+` "$out/`+name+`"`) {
			t.Errorf("src/build.sh does not link %s beside the release binaries", name)
		}
		if !slices.Contains(bundleFiles, "launchers/"+name) {
			t.Errorf("bundleFiles does not require launchers/%s", name)
		}
		if !executableFiles["launchers/"+name] {
			t.Errorf("executableFiles does not mark launchers/%s executable", name)
		}
		if _, ok := systemReleasePaths().commandLinks()[name]; !ok {
			t.Errorf("setup does not link the %s command", name)
		}
	}
}
