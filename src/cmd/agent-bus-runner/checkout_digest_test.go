package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

func checkoutDigestFixture(t *testing.T) (*runner, *core.Bus, string) {
	t.Helper()
	r, b, _, tokens := configurationFixtureTokens(t, "", "printf sibling", io.Discard)
	checkout := t.TempDir()
	src := filepath.Join(checkout, "src")
	writeFile(t, filepath.Join(checkout, ".git"), "fixture worktree marker\n")
	writeFile(t, filepath.Join(src, "go.mod"), "module fixture\n")
	r.bundled = filepath.Join(src, "agents")
	writeFile(t, filepath.Join(r.bundled, packProtocolName), `{"protocol":1,"protocol_min":1}`)
	writeFile(t, filepath.Join(r.host, "agents.json"), `{
		"fixture": {"sandbox":"off"},
		"checkout": {"enabled":true,"sandbox":"off"},
		"installed": {"enabled":true,"sandbox":"off"}
	}`)
	for _, name := range []string{"#checkout@h", "#installed@h"} {
		if _, err := b.Register(protocol.Record{Name: name, Kind: protocol.KindAgent, Owner: "owner@h"}); err != nil {
			t.Fatal(err)
		}
		token, err := tokens.Issue(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(r.tokenFile(name), []byte(token), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return r, b, src
}

// The kept worker snapshots the support file at process start. A later reply
// can distinguish a real replacement from a reread by the original process.
func writeDigestWorker(t *testing.T, dir, input string) {
	t.Helper()
	writeFile(t, filepath.Join(dir, "agent.json"), `{"description":"Digest fixture","command":"./worker.sh","form":"jsonl","processes":1,"deadline":"2s"}`)
	script := filepath.Join(dir, "worker.sh")
	writeFile(t, script, "#!/bin/sh\nset -eu\n"+idOf+`
cd "$(dirname "$0")"
version=$(cat `+strconv.Quote(input)+`)
printf '%s\n' "$version" >>"$AGENT_BUS_WORK/digest-starts"
while read -r line; do
    printf '{"message_id":"%s","body":"%s"}\n' "$(idof "$line")" "$version"
done
`)
	if err := os.Chmod(script, 0755); err != nil {
		t.Fatal(err)
	}
}

type digestWorkerState struct {
	digest string
	reply  string
	starts string
}

func readDigestWorker(t *testing.T, r *runner, b *core.Bus, key string) digestWorkerState {
	t.Helper()
	name := "#" + key + "@h"
	r.mu.Lock()
	s := r.served[name]
	var path, digest string
	if s != nil {
		path, digest = filepath.Join(s.work, "digest-starts"), s.in.Digest
	}
	r.mu.Unlock()
	if s == nil {
		t.Fatalf("missing digest fixture %s: %+v", key, directoryRow(t, r, key))
	}
	if _, err := b.Send(protocol.Envelope{From: "owner@h", To: name, Body: "version"}); err != nil {
		t.Fatal(err)
	}
	reply := configurationReply(t, b)
	starts, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return digestWorkerState{digest, reply.Body, string(starts)}
}

func TestReloadDigestsLinkedPackageDespiteRootName(t *testing.T) {
	for _, name := range []string{"x.local", "x.pyc", "__pycache__"} {
		t.Run(name, func(t *testing.T) {
			r, b, original := configurationFixture(t, "", "printf unused")
			dir := filepath.Join(t.TempDir(), name)
			writeDigestWorker(t, dir, "version")
			input := filepath.Join(dir, "version")
			writeFile(t, input, "old\n")
			link := filepath.Dir(original)
			if err := os.RemoveAll(link); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(dir, link); err != nil {
				t.Fatal(err)
			}
			r.reload()
			before := readDigestWorker(t, r, b, "fixture")
			if before.reply != "old" || before.starts != "old\n" {
				t.Fatalf("linked fixture did not start on old code: %+v", before)
			}
			writeFile(t, input, "new\n")
			r.reload()
			after := readDigestWorker(t, r, b, "fixture")
			if after.digest == before.digest || after.reply != "new" || after.starts != "old\nnew\n" {
				t.Fatalf("editing package %s must change its digest and restart the worker: reply %q, starts %q, digest changed %t (before %s)",
					name, after.reply, after.starts, after.digest != before.digest, before.digest)
			}
		})
	}
}

func TestReloadIgnoresGeneratedDigestInputs(t *testing.T) {
	r, b, _ := checkoutDigestFixture(t)
	shared := filepath.Join(r.bundled, "shared")
	input := filepath.Join(shared, "change_sync.py")
	writeFile(t, input, "old\n")
	agent := filepath.Join(r.bundled, "checkout")
	writeDigestWorker(t, agent, input)
	ordinary := filepath.Join(agent, "ordinary.py")
	writeFile(t, ordinary, "original\n")
	r.reload()
	before := readDigestWorker(t, r, b, "checkout")
	if before.reply != "old" || before.starts != "old\n" {
		t.Fatalf("checkout fixture did not start on old support: %+v", before)
	}

	paths := []string{
		"__pycache__/cache",
		"standalone.pyc",
		"settings.local.json",
		"scratch.local-dir/nested.py",
	}
	assertUnchanged := func(step string) {
		t.Helper()
		if got := readDigestWorker(t, r, b, "checkout"); got != before {
			t.Fatalf("%s changed digest or restarted the checkout worker: got %+v, want %+v", step, got, before)
		}
	}
	for _, root := range []string{agent, shared} {
		for _, path := range paths {
			writeFile(t, filepath.Join(root, path), "generated\n")
		}
	}
	r.reload()
	assertUnchanged("adding generated files on reload")

	for _, root := range []string{agent, shared} {
		for _, path := range paths {
			writeFile(t, filepath.Join(root, path), "regenerated\n")
		}
	}
	if err := r.control("start", "fixture"); err != nil {
		t.Fatal(err)
	}
	assertUnchanged("changing generated files on a rereading control")

	for _, root := range []string{agent, shared} {
		for _, path := range []string{"__pycache__", "standalone.pyc", "settings.local.json", "scratch.local-dir"} {
			if err := os.RemoveAll(filepath.Join(root, path)); err != nil {
				t.Fatal(err)
			}
		}
	}
	r.reload()
	assertUnchanged("removing generated files on reload")

	writeFile(t, ordinary, "edited\n")
	r.reload()
	edited := readDigestWorker(t, r, b, "checkout")
	if edited.digest == before.digest || edited.starts != "old\nold\n" {
		t.Fatalf("an ordinary code edit must change digest and restart: %+v", edited)
	}
	if err := os.Chmod(ordinary, 0755); err != nil {
		t.Fatal(err)
	}
	r.reload()
	executable := readDigestWorker(t, r, b, "checkout")
	if executable.digest == edited.digest || executable.starts != "old\nold\nold\n" {
		t.Fatalf("an executable-mode change must change digest and restart: %+v", executable)
	}
}

func TestReloadTracksCheckoutSupportAndIsolatesInstalledPackages(t *testing.T) {
	for _, path := range []string{
		"agents/shared/change_sync.py",
		"agents/shared/subscriptions.ts",
		"clients/python/agent_bus/client.py",
		"clients/typescript/src/index.ts",
		"agents/VERSION",
		"internal/version/VERSION",
	} {
		t.Run(path, func(t *testing.T) {
			r, b, src := checkoutDigestFixture(t)
			input := filepath.Join(src, filepath.FromSlash(path))
			writeFile(t, input, "old\n")
			writeDigestWorker(t, filepath.Join(r.bundled, "checkout"), input)
			installed := filepath.Join(r.agents, "installed")
			vendored := "support/value"
			writeDigestWorker(t, installed, vendored)
			writeFile(t, filepath.Join(installed, vendored), "old\n")
			stageSource := filepath.Join(r.bundled, "installed")
			writeDigestWorker(t, stageSource, vendored)
			writeFile(t, filepath.Join(stageSource, "package.sh"), `#!/bin/sh
set -eu
here=$(dirname "$0")
mkdir -p "$1/support"
cp -p "$here/agent.json" "$here/worker.sh" "$1/"
cp "$here/../../`+path+`" "$1/support/value"
`)
			r.reload()
			checkoutBefore := readDigestWorker(t, r, b, "checkout")
			installedBefore := readDigestWorker(t, r, b, "installed")
			if checkoutBefore.reply != "old" || checkoutBefore.starts != "old\n" ||
				installedBefore.reply != "old" || installedBefore.starts != "old\n" {
				t.Fatalf("expected one old worker per source, checkout %+v; installed %+v", checkoutBefore, installedBefore)
			}

			writeFile(t, input, "new\n")
			r.reload()
			checkoutAfter := readDigestWorker(t, r, b, "checkout")
			if checkoutAfter.digest == checkoutBefore.digest || checkoutAfter.reply != "new" || checkoutAfter.starts != "old\nnew\n" {
				t.Fatalf("shared-only edit must change digest and restart the checkout worker: got reply %q, starts %q, digest changed %t",
					checkoutAfter.reply, checkoutAfter.starts, checkoutAfter.digest != checkoutBefore.digest)
			}
			if got := readDigestWorker(t, r, b, "installed"); got != installedBefore {
				t.Fatalf("checkout edit changed the installed worker: got %+v, want %+v", got, installedBefore)
			}

			if err := r.installPackage(context.Background(), "install --replace installed"); err != nil {
				t.Fatal(err)
			}
			got := readDigestWorker(t, r, b, "installed")
			if got.digest == installedBefore.digest || got.reply != "new" || got.starts != "old\nnew\n" {
				t.Fatalf("replacement did not restart with the new vendored bytes: %+v", got)
			}
		})
	}
}
