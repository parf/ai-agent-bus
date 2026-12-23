package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/core"
)

type reloadLog struct {
	lockedOutput
	seen int
}

// changedLines are the reload lines that name a changed path, since the last call.
func (o *reloadLog) changedLines() []string {
	all := o.String()
	var lines []string
	for _, line := range strings.Split(all[o.seen:], "\n") {
		if strings.Contains(line, "package changed") {
			lines = append(lines, line)
		}
	}
	o.seen = len(all)
	return lines
}

// ignoreFixture serves one kept worker whose package lists the entries.
func ignoreFixture(t *testing.T, entries ...string) (*runner, *core.Bus, string, *reloadLog) {
	t.Helper()
	r, b, _ := checkoutDigestFixture(t)
	out := &reloadLog{}
	r.say = out
	dir := filepath.Join(r.agents, "installed")
	writeDigestWorker(t, dir, "value")
	writeFile(t, filepath.Join(dir, "value"), "v\n")
	setIgnored(t, dir, append([]string{}, entries...))
	return r, b, dir, out
}

func setIgnored(t *testing.T, dir string, value any) {
	t.Helper()
	path := filepath.Join(dir, "agent.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	doc := map[string]any{}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	doc["ignore_changes"] = value
	writeFile(t, path, string(mustJSON(doc)))
}

func TestReloadLeavesOutIgnoredChanges(t *testing.T) {
	r, b, dir, out := ignoreFixture(t, "notes", "data/cache.json", "link", "missing/later")
	for _, path := range []string{"notes/a.md", "notes/deep/b.md", "data/cache.json", "data/kept.json", "notes2", "x/notes/a.md", "Notes/a.md", "aside/a"} {
		writeFile(t, filepath.Join(dir, path), "old\n")
	}
	if err := os.Symlink("aside", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	r.reload()
	want := readDigestWorker(t, r, b, "installed")
	if want.starts != "v\n" {
		t.Fatalf("the worker did not start once: %+v", want)
	}

	writeFile(t, filepath.Join(dir, "notes/a.md"), "new\n")
	writeFile(t, filepath.Join(dir, "notes/deep/b.md"), "new\n")
	writeFile(t, filepath.Join(dir, "notes/added.md"), "new\n")
	writeFile(t, filepath.Join(dir, "data/cache.json"), "new\n")
	writeFile(t, filepath.Join(dir, "missing/keep"), "")
	if err := os.RemoveAll(filepath.Join(dir, "missing")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("elsewhere", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	r.reload()
	if got := readDigestWorker(t, r, b, "installed"); got != want {
		t.Fatalf("a listed change restarted the worker: got %+v, want %+v", got, want)
	}
	if lines := out.changedLines(); len(lines) != 0 {
		t.Fatalf("a listed change was named: %q", lines)
	}

	// Each of these is beside a listed path, never under it.
	for _, path := range []string{"notes2", "x/notes/a.md", "Notes/a.md", "data/kept.json", "aside/a"} {
		writeFile(t, filepath.Join(dir, path), "SECRET-CONTENT\n")
		r.reload()
		got := readDigestWorker(t, r, b, "installed")
		if want.starts += "v\n"; got.starts != want.starts || got.digest == want.digest {
			t.Fatalf("changing %s did not restart the worker once: %+v", path, got)
		}
		want.digest = got.digest
		lines := out.changedLines()
		if len(lines) != 1 || !strings.HasSuffix(lines[0], `: installed: package changed since its last load, first at "`+path+`"`) {
			t.Fatalf("changing %s was told as %q", path, lines)
		}
	}
}

func TestReloadNamesTheFirstChangedPath(t *testing.T) {
	a := compared{{{"b", "1"}, {"c", "1"}, {"d", "1"}}, {{"agents/VERSION", "1"}}, {{"settings.json", "1"}}}
	for _, c := range []struct {
		name string
		next compared
		want string
	}{
		{"nothing", a, ""},
		{"two changed", compared{{{"b", "1"}, {"c", "2"}, {"d", "2"}}, a[1], a[2]}, "c"},
		{"one added", compared{{{"a", "1"}, {"b", "1"}, {"c", "1"}, {"d", "2"}}, a[1], a[2]}, "a"},
		{"one removed", compared{{{"c", "1"}, {"d", "2"}}, a[1], a[2]}, "b"},
		{"a shared input", compared{a[0], {{"agents/VERSION", "2"}}, a[2]}, "agents/VERSION"},
		{"an override", compared{a[0], a[1], nil}, "settings.json"},
	} {
		if got := a.firstChanged(c.next); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestReloadNamesSharedInputsAndOverrides(t *testing.T) {
	r, b, _ := checkoutDigestFixture(t)
	out := &reloadLog{}
	r.say = out
	shared := filepath.Join(r.bundled, "shared", "input.py")
	writeFile(t, shared, "old\n")
	dir := filepath.Join(r.bundled, "checkout")
	writeDigestWorker(t, dir, shared)
	writeFile(t, filepath.Join(dir, "settings.json"), `{"a":1}`)
	// The same path as a shared input's, but the package's own: only that one is left out.
	setIgnored(t, dir, []string{"agents/shared"})
	r.reload()
	readDigestWorker(t, r, b, "checkout")
	out.changedLines()
	writeFile(t, shared, "new\n")
	r.reload()
	if got := readDigestWorker(t, r, b, "checkout"); got.starts != "old\nnew\n" {
		t.Fatalf("a shared input did not restart the worker: %+v", got)
	}
	if lines := out.changedLines(); len(lines) != 1 || !strings.HasSuffix(lines[0], `"agents/shared/input.py"`) {
		t.Fatalf("a shared input was told as %q", lines)
	}

	// An override needs a sandbox to be served, so its comparison is read from the load.
	loaded := func() installed {
		t.Helper()
		list, err := loadSources(r.sources(), r.host)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(list, func(in installed) bool { return in.Key == "checkout" })
		if i < 0 || list[i].Refused != "" {
			t.Fatalf("the checkout worker did not load: %+v", list)
		}
		return list[i]
	}
	before := loaded()
	writeFile(t, filepath.Join(r.host, "checkout", "settings.json"), `{"a":2}`)
	if got := before.Compared.firstChanged(loaded().Compared); got != "settings.json" {
		t.Fatalf("an override was named %q", got)
	}
}

func TestIgnoredPathsMayNotHideProtectedFiles(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside")
	writeFile(t, outside, "")
	for _, path := range []string{"bin/tool", "lib/deep/run.sh", "pics/a.webp", "conf/real.dist", "conf/agent.json", "conf/protocol.json", "way/readme", "notes/a.md", "far/end/x", "src/keep"} {
		writeFile(t, filepath.Join(dir, path), "")
	}
	for name, target := range map[string]string{
		"run":           "lib/deep/run.sh",
		"env.dist":      "conf/real.dist",
		"agent.json":    "conf/agent.json",
		"protocol.json": "conf/protocol.json",
		"chain":         "way/next",
		"way/next":      "../folder/x",
		"folder":        "far/end",
		"abs":           filepath.Join(dir, "lib/deep/run.sh"),
		"loop":          "loop2",
		"loop2":         "loop",
		"out":           outside,
		"dangling":      "later/file",
	} {
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(dir, alias); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, command, image string
		refused, allowed     []string
	}{
		{"always", "true", "", []string{"agent.json", "protocol.json", "env.dist"}, []string{"bin", "lib", "notes", "src/keep", "pics"}},
		{"what they link to", "true", "", []string{"conf", "conf/agent.json", "conf/protocol.json", "conf/real.dist"}, []string{"conf2", "conf/other"}},
		{"image", "true", "pics/a.webp", []string{"pics", "pics/a.webp"}, []string{"pics/b.webp", "pic"}},
		{"relative", "./bin/tool --x", "", []string{"bin", "bin/tool"}, []string{"bin/other", "lib"}},
		{"without ./", "python3 bin/tool", "", []string{"bin", "bin/tool"}, []string{"lib"}},
		{"later word with ./", "python3 ./bin/tool", "", []string{"bin", "bin/tool"}, nil},
		{"single quotes", "sh 'bin/tool'", "", []string{"bin/tool"}, nil},
		{"double quotes", `sh "bin/tool"`, "", []string{"bin/tool"}, nil},
		{"absolute", "sh " + filepath.Join(dir, "bin/tool"), "", []string{"bin", "bin/tool"}, nil},
		{"absolute by another way in", "sh " + filepath.Join(alias, "bin/tool"), "", []string{"bin", "bin/tool"}, nil},
		{"absolute outside", "sh " + outside, "", nil, []string{"bin", "lib"}},
		{"a word that is no file", "sh nothing/here src", "", nil, []string{"nothing", "nothing/here", "src"}},
		{"link", "./run", "", []string{"run", "lib", "lib/deep", "lib/deep/run.sh"}, []string{"lib/other", "bin"}},
		{"absolute link", "./abs", "", []string{"abs", "lib/deep/run.sh"}, nil},
		{"chain", "./chain", "", []string{"chain", "way", "way/next", "folder", "far", "far/end", "far/end/x"}, []string{"way/readme", "far/other"}},
		{"through a linked folder", "./folder/x", "", []string{"folder", "far/end/x"}, nil},
		{"dangling", "./dangling", "", []string{"dangling", "later", "later/file"}, nil},
		{"loop", "./loop", "", []string{"loop", "loop2"}, []string{"lib", "bin"}},
		{"out of the package", "./out", "", []string{"out"}, []string{"lib", "bin"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			check := func(entry string) error {
				a := agentFile{Command: c.command, Image: c.image}
				a.IgnoreChanges = []string{"notes", entry}
				return a.checkIgnoredPaths(dir)
			}
			for _, entry := range c.refused {
				err := check(entry)
				if err == nil {
					t.Errorf("%q was accepted", entry)
				} else if !strings.Contains(err.Error(), `ignore_changes "`+entry+`" `) || !strings.Contains(err.Error(), "always count") {
					t.Errorf("%q was refused as %q, without the entry and the reason", entry, err)
				}
			}
			for _, entry := range c.allowed {
				if err := check(entry); err != nil {
					t.Errorf("%q was refused: %v", entry, err)
				}
			}
		})
	}
}

func TestABadIgnoredPathStopsTheRunningAgentUntilFixed(t *testing.T) {
	r, b, dir, _ := ignoreFixture(t, "notes")
	r.reload()
	if got := readDigestWorker(t, r, b, "installed"); got.starts != "v\n" {
		t.Fatalf("the worker did not start: %+v", got)
	}
	for _, c := range []struct {
		value any
		why   string
	}{
		{[]string{"notes", "../up"}, `agent.json: ignore_changes "../up" has a ".." part`},
		{[]string{"worker.sh"}, `agent.json: ignore_changes "worker.sh" is a file whose changes always count, which command names`},
		{"notes", "ignore_changes must be an array of package paths"},
		{nil, "agent.json: ignore_changes must be an array of package paths"},
	} {
		setIgnored(t, dir, c.value)
		r.reload()
		if row := directoryRow(t, r, "installed"); row.State != "refused" || !strings.Contains(row.Reason, c.why) {
			t.Fatalf("%v: state %q, reason %q, want refused with %q", c.value, row.State, row.Reason, c.why)
		}
		if s := r.served["#installed@h"]; s != nil {
			t.Fatalf("%v: a refused package is still served", c.value)
		}
		setIgnored(t, dir, []string{"notes"})
		r.reload()
		if got := readDigestWorker(t, r, b, "installed"); got.reply != "v" {
			t.Fatalf("%v: the fixed package did not come back: %+v", c.value, got)
		}
	}
}

func TestAHostMayNotOverrideIgnoredPaths(t *testing.T) {
	r, _, _, _ := ignoreFixture(t)
	writeFile(t, filepath.Join(r.host, "installed", "agent.json"), `{"ignore_changes":["notes"]}`)
	list, err := load(r.agents, r.host)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(list, func(in installed) bool { return in.Key == "installed" })
	if i < 0 || !strings.Contains(list[i].Refused, "ignore_changes may not be overridden") {
		t.Fatalf("the override was not refused by name: %+v", list)
	}
}
