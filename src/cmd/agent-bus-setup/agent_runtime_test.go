package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestBundledAgentsRunOutsideCheckout(t *testing.T) {
	root := t.TempDir()
	script, err := filepath.Abs("../../agents/package.sh")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", script, root)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("export runtime: %v: %s", err, out)
	}
	check, err := filepath.Abs("../../acceptance/agent-runtime.py")
	if err != nil {
		t.Fatal(err)
	}
	// Give the pack a version no agent has: an agent that reports the pack's
	// (or the bus's) instead of its own agent.json version must fail the check.
	packs := 0
	if err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() == "VERSION" && filepath.Base(filepath.Dir(path)) == "agents" {
			packs++
			return os.WriteFile(path, []byte("9.8.7\n"), 0644)
		}
		return err
	}); err != nil || packs < 2 {
		t.Fatalf("pack VERSION files: %d, %v", packs, err)
	}
	cmd = exec.Command("python3", check, root)
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("outside-checkout runtime: %v: %s", err, out)
	}
	for _, name := range []string{"agents/eventlog/agent.json", "agents/eventlog/eventlog.py", "agents/eventlog/env.dist", "agents/eventlog/config.json.dist", "agents/eventlog/LICENSE.md", "agents/eventlog/licenses/NOTICE.md", "agents/eventlog/support/agents/shared/metadata.py", "agents/eventlog/support/agents/shared/event_rings.py", "agents/eventlog/support/agents/shared/subscriptions.py", "agents/eventlog/support/agents/shared/subscription_filters.py", "agents/eventlog/support/clients/LICENSE.md", "agents/eventlog/support/internal/version/VERSION", "agents/eventlog/support/agents/VERSION", "agents/eventlog/support/agents/protocol.json", "agents/eventlog/support/clients/python/agent_bus/__init__.py", "agents/eventlog/support/clients/python/agent_bus/_version.py", "agents/eventlog/support/clients/python/agent_bus/client.py", "agents/eventlog/support/clients/python/agent_bus/errors.py", "agents/eventlog/support/clients/python/agent_bus/protocol.py", "agents/eventlog/support/clients/python/agent_bus/message.py", "agents/eventlog/support/clients/python/agent_bus/storage.py", "agents/eventlog/support/clients/python/agent_bus/transport.py", "agents/shared/event_rings.py", "agents/shared/change_sync.py", "agents/shared/subscriptions.py", "agents/shared/subscription_filters.py", "agents/shared/metadata.py", "agents/shared/envfile.py", "agents/shared/mail_oauth.py", "agents/smtp/support/agents/shared/mail_oauth.py", "agents/fetch/worker.py", "agents/fetch/policy.py", "agents/fetch/transport.py", "agents/fetch/extract.py", "agents/fetch/support/agents/shared/metadata.py", "agents/webhook/rules.py", "agents/webhook/incoming.py", "agents/webhook/outgoing.py", "agents/webhook/support/agents/shared/envfile.py", "agents/imap/cache.py", "agents/imap/wire.py", "agents/imap/budget.py", "agents/imap/matching.py", "agents/imap/progress.py", "agents/imap/outbox.py", "agents/imap/publication.py", "agents/imap/forwarding.py", "agents/imap/mailbox_session.py", "agents/imap/support/agents/shared/mail.py", "agents/imap/support/agents/shared/mail_oauth.py", "agents/imap/support/agents/shared/subscriptions.py", "agents/imap/support/agents/shared/subscription_filters.py", "agents/imap/support/clients/python/agent_bus/client.py", "agents/shared/mail.py", "agents/smtp/support/agents/shared/mail.py", "agents/shared/provider_http.py", "agents/ai/support/agents/shared/provider_http.py", "agents/voyage/support/agents/shared/provider_http.py", "agents/qdrant/support/agents/shared/provider_http.py", "agents/rag/core.py", "agents/rag/namespaces.py", "agents/rag/support/agents/shared/metadata.py", "agents/rag/support/clients/python/agent_bus/client.py", "agents/standalone/tmux-sessions/config.json.dist", "clients/python/agent_bus/client.py", "agents/standalone/logwatch/logwatch.py"} {
		content, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
		cmd = exec.Command("python3", "-S", check, root)
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("missing %s passed runtime check: %s", name, out)
		}
		if strings.Contains(string(out), "Traceback (most recent call last)") || !strings.Contains(string(out), "agent runtime check failed:") {
			t.Fatalf("missing %s must fail without an unhandled Python exception: %s", name, out)
		}
		if err := os.WriteFile(filepath.Join(root, name), content, 0644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBuildShipsAgentRuntimeAndSetupKeepsItRunnable(t *testing.T) {
	root := t.TempDir()
	tools := t.TempDir()
	// Build the real runtime output without recompiling the Go programs inside
	// their own test. The TypeScript bundles and copied native files are real.
	// `go env` still answers from the real go, so a packager that reads the
	// build platform from it (db's wheels) runs its own path (J213).
	realGo, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	stub := "#!/bin/sh\n[ \"$1\" = env ] && exec '" + realGo + "' \"$@\"\nexit 0\n"
	if err := os.WriteFile(filepath.Join(tools, "go"), []byte(stub), 0755); err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs("../../build.sh")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", script, root)
	cmd.Env = append(os.Environ(), "PATH="+tools+string(os.PathListSeparator)+os.Getenv("PATH"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build runtime: %v: %s", err, out)
	}
	installed := t.TempDir()
	err = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		name, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		return copyBundleFile(root, installed, name)
	})
	if err != nil {
		t.Fatal(err)
	}
	check, err := filepath.Abs("../../acceptance/agent-runtime.py")
	if err != nil {
		t.Fatal(err)
	}
	cmd = exec.Command("python3", check, installed)
	cmd.Dir = installed
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("installed runtime outside checkout: %v: %s", err, out)
	}
}

func TestMissingAgentHelperIsRefusedBeforeSetup(t *testing.T) {
	for _, name := range []string{"mcp/tags.ts", "agents/eventlog/agent.json", "agents/eventlog/eventlog.py", "agents/eventlog/env.dist", "agents/eventlog/config.json.dist", "agents/eventlog/LICENSE.md", "agents/eventlog/licenses/NOTICE.md", "agents/eventlog/support/agents/shared/metadata.py", "agents/eventlog/support/agents/shared/event_rings.py", "agents/eventlog/support/agents/shared/subscriptions.py", "agents/eventlog/support/agents/shared/subscription_filters.py", "agents/eventlog/support/clients/LICENSE.md", "agents/eventlog/support/internal/version/VERSION", "agents/eventlog/support/agents/VERSION", "agents/eventlog/support/agents/protocol.json", "agents/eventlog/support/clients/python/agent_bus/__init__.py", "agents/eventlog/support/clients/python/agent_bus/_version.py", "agents/eventlog/support/clients/python/agent_bus/client.py", "agents/eventlog/support/clients/python/agent_bus/errors.py", "agents/eventlog/support/clients/python/agent_bus/protocol.py", "agents/eventlog/support/clients/python/agent_bus/message.py", "agents/eventlog/support/clients/python/agent_bus/storage.py", "agents/eventlog/support/clients/python/agent_bus/transport.py", "agents/shared/event_rings.py", "agents/shared/change_sync.py", "agents/shared/subscriptions.py", "agents/shared/subscription_filters.py", "agents/shared/metadata.py", "agents/shared/envfile.py", "agents/shared/mail_oauth.py", "agents/smtp/support/agents/shared/mail_oauth.py", "agents/fetch/worker.py", "agents/fetch/policy.py", "agents/fetch/transport.py", "agents/fetch/extract.py", "agents/fetch/support/agents/shared/metadata.py", "agents/webhook/rules.py", "agents/webhook/incoming.py", "agents/webhook/outgoing.py", "agents/webhook/support/agents/shared/envfile.py", "agents/imap/cache.py", "agents/imap/wire.py", "agents/imap/budget.py", "agents/imap/matching.py", "agents/imap/progress.py", "agents/imap/outbox.py", "agents/imap/publication.py", "agents/imap/forwarding.py", "agents/imap/mailbox_session.py", "agents/imap/support/agents/shared/mail.py", "agents/imap/support/agents/shared/mail_oauth.py", "agents/imap/support/agents/shared/subscriptions.py", "agents/imap/support/agents/shared/subscription_filters.py", "agents/imap/support/clients/python/agent_bus/client.py", "agents/shared/mail.py", "agents/smtp/support/agents/shared/mail.py", "agents/shared/provider_http.py", "agents/ai/support/agents/shared/provider_http.py", "agents/voyage/support/agents/shared/provider_http.py", "agents/qdrant/support/agents/shared/provider_http.py", "agents/rag/core.py", "agents/rag/namespaces.py", "agents/rag/support/agents/shared/metadata.py", "agents/rag/support/clients/python/agent_bus/client.py", "agents/standalone/tmux-sessions/config.json.dist", "agents/ai/support/agents/shared/metadata.py", "agents/ai/support/agents/VERSION", "agents/ai/support/agents/protocol.json", "agents/sms-telnyx/support/agents/shared/metadata.py", "agents/sms-telnyx/support/agents/VERSION", "agents/sms-telnyx/support/agents/protocol.json"} {
		t.Run(name, func(t *testing.T) {
			root := fixtureBundle(t, "agent-helper")
			if err := os.Remove(filepath.Join(root, name)); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root, "MANIFEST.sha256")
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var kept []string
			for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
				if !strings.HasSuffix(line, "  "+name) {
					kept = append(kept, line)
				}
			}
			if err := os.WriteFile(path, []byte(strings.Join(kept, "\n")+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := checkBundle(root); err == nil || !strings.Contains(err.Error(), name) {
				t.Fatalf("missing helper %s accepted or unnamed: %v", name, err)
			}
		})
	}
}

func TestAgentRuntimeMethodMismatchNamesAgentAndBothSets(t *testing.T) {
	root := t.TempDir()
	cmd := exec.Command("../../agents/package.sh", root)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("export runtime: %v: %s", err, out)
	}
	// The packaged RAG answers a method set its own agent.json does not list:
	// get is gone and unexpected_runtime_fixture is new. The check reads the
	// expected set from that agent.json, so it must name both.
	stub := `import json, pathlib
m = json.loads((pathlib.Path(__file__).parent / 'agent.json').read_text())
methods = dict(m['methods'])
methods['unexpected_runtime_fixture'] = methods.pop('get')
print(json.dumps({'version': m['version'], 'methods': methods}))
`
	if err := os.WriteFile(filepath.Join(root, "agents/rag/rag.py"), []byte(stub), 0600); err != nil {
		t.Fatal(err)
	}
	check, err := filepath.Abs("../../acceptance/agent-runtime.py")
	if err != nil {
		t.Fatal(err)
	}
	cmd = exec.Command("python3", check, root)
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("changed methods accepted: %s", out)
	}
	for _, want := range []string{"rag methods: expected=", "actual=", "missing=['get']", "extra=['unexpected_runtime_fixture']"} {
		if !strings.Contains(string(out), want) {
			t.Fatalf("method mismatch lacks %q: %s", want, out)
		}
	}
}

func TestAgentRuntimeScopeKeepsExactMethodComparison(t *testing.T) {
	code := `import runpy
m = runpy.run_path('../../acceptance/agent-runtime.py')
expected, check = m['expected_methods'], m['assert_methods']
manifest = {'methods': {'help': {}, 'health': {}, 'sensors': {}, 'load': {}}}
for agent, uid, want in [('server-info', 1000, {'help', 'load'}), ('server-info', 0, set(manifest['methods'])), ('other', 1000, set(manifest['methods']))]:
    methods = expected(agent, manifest, uid)
    assert methods == want, (agent, uid, methods)
    check(agent, methods, want)
    for wrong in (want - {'load'}, want | {'unexpected'}):
        try:
            check(agent, methods, wrong)
        except AssertionError:
            pass
        else:
            raise AssertionError('inexact methods accepted')
try:
    check('server-info', expected('server-info', manifest, 1000), {'help','load','health'})
except AssertionError as error:
    assert "extra=['health']" in str(error), str(error)
else:
    raise AssertionError('nonroot health incorrectly accepted')
assert set(manifest['methods']) == {'help', 'health', 'sensors', 'load'}
# Help that counts hidden methods may leave out only the role methods it counts.
import json, os, pathlib, sys, tempfile
gate = m['assert_manifest_methods']
directory = pathlib.Path(tempfile.mkdtemp(dir=sys.argv[1]))
(directory / 'agent.json').write_text(json.dumps({'methods': {'help': {}, 'list': {}, 'drop': {'role': 'admin'}}}))
gate('other', directory, {'methods': {'help': {}, 'list': {}, 'drop': {}}})
gate('other', directory, {'methods': {'help': {}, 'list': {}}, 'hidden_methods': {'count': 1}})
for answer, word in [({'methods': {'help': {}}, 'hidden_methods': {'count': 1}}, "missing=['list']"),
                     ({'methods': {'help': {}, 'list': {}}, 'hidden_methods': {'count': 0}}, 'hidden methods: count=0'),
                     ({'methods': {'help': {}, 'list': {}}}, "missing=['drop']")]:
    try:
        gate('other', directory, answer)
    except AssertionError as error:
        assert word in str(error), (word, str(error))
    else:
        raise AssertionError('wrong help accepted: %r' % answer)
`
	cmd := exec.Command("python3", "-B", "-c", code, t.TempDir())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("runtime scope comparison: %v: %s", err, out)
	}
}
