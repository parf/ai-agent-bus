package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"testing"

	"github.com/parf/ai-agent-bus/internal/version"
	"golang.org/x/sys/unix"
)

var requiredBundleContract = []string{
	"agent-bus", "agent-busd", "agent-bus-admin", "agent-bus-runner", "agent-bus-setup", "agent-bus-token",
	"web/server.ts", "web/agent-bus-web.service", "web/agent-bus-admin-mcp.service",
	".claude-plugin/marketplace.json", "plugin/.claude-plugin/plugin.json", "plugin/channel.ts", "mcp/tags.ts", "plugin/commands/ls.md", "plugin/commands/send.md",
	"plugin/skills/add-agent/SKILL.md", "plugin/skills/create-mount/SKILL.md", "plugin/skills/diagnose-offline-agent/SKILL.md",
	"plugin/skills/rotate-secret/SKILL.md", "plugin/skills/set-up-bundled-agent/SKILL.md",
	"agent-bus-ts", // the compiled MCP face, launcher and web face (src/ts-main.ts)
	"agent-bus-mcp",
	"launchers/ab-claude", "launchers/ab-codex", "launchers/ab-opencode", "launchers/ab-agy",
	"internal/version/VERSION", "internal/capabilities/capabilities.json", "agents/VERSION", "agents/protocol.json", "LICENSE.md", "licenses/NOTICE.md", "INSTALL.md",
	"INSTALL-linux.md", "INSTALL-macos-user.md", "INSTALL-macos.md",
	"agents/slack/agent.json", "agents/slack/agent.webp",
	"agents/slack/licenses/NOTICE.md",
	"agents/slack/env.dist",
	"agents/slack/slack.js",
	"agents/telegram/agent.json", "agents/telegram/agent.webp",
	"agents/telegram/licenses/NOTICE.md",
	"agents/telegram/env.dist",
	"agents/telegram/telegram.js",
	"agents/nc-talk/agent.json",
	"agents/nc-talk/licenses/NOTICE.md",
	"agents/nc-talk/env.dist",
	"agents/nc-talk/nc-talk.js",
	"agents/ai/support/agents/shared/provider_http.py", "agents/ai/support/agents/shared/bigfile_input.py", "agents/ai/support/agents/shared/envfile.py", "agents/ai/support/agents/shared/sigv4.py", "agents/ai/bedrock_backend.py",
	"agents/shared/file_caller.py", "agents/ai/support/agents/shared/file_caller.py", "agents/bedrock/support/agents/shared/file_caller.py", "agents/imap/support/agents/shared/file_caller.py", "agents/rag/support/agents/shared/file_caller.py",
	"agents/shared/provider_http.py", "agents/shared/bigfile_input.py", "agents/shared/batch_job.py", "agents/shared/batch_runner.py", "agents/shared/sigv4.py",
	"agents/bedrock/agent.json", "agents/bedrock/env.dist",
	"agents/bedrock/bedrock.py", "agents/bedrock/support/agents/shared/sigv4.py",
	"agents/bedrock/LICENSE.md", "agents/bedrock/licenses/NOTICE.md",
	"agents/bedrock/support/agents/shared/metadata.py", "agents/bedrock/support/agents/shared/provider_http.py",
	"agents/bedrock/support/agents/shared/envfile.py", "agents/bedrock/support/agents/shared/bigfile_input.py",
	"agents/bedrock/support/agents/VERSION", "agents/bedrock/support/agents/protocol.json",
	"agents/bedrock/support/internal/version/VERSION", "agents/bedrock/support/clients/LICENSE.md",
	"agents/bedrock/support/clients/python/agent_bus/__init__.py",
	"agents/bedrock/support/clients/python/agent_bus/_version.py",
	"agents/bedrock/support/clients/python/agent_bus/client.py",
	"agents/bedrock/support/clients/python/agent_bus/errors.py",
	"agents/bedrock/support/clients/python/agent_bus/protocol.py",
	"agents/bedrock/support/clients/python/agent_bus/message.py",
	"agents/bedrock/support/clients/python/agent_bus/storage.py",
	"agents/bedrock/support/clients/python/agent_bus/transport.py",
	"agents/voyage/agent.json", "agents/voyage/agent.webp",
	"agents/voyage/env.dist",
	"agents/voyage/voyage.py", "agents/voyage/batch.py",
	"agents/voyage/LICENSE.md",
	"agents/voyage/licenses/NOTICE.md",
	"agents/voyage/support/agents/shared/metadata.py",
	"agents/voyage/support/agents/shared/provider_http.py", "agents/voyage/support/agents/shared/batch_job.py", "agents/voyage/support/agents/shared/batch_runner.py",
	"agents/voyage/support/agents/VERSION", "agents/voyage/support/agents/protocol.json",
	"agents/voyage/support/internal/version/VERSION", "agents/voyage/support/clients/LICENSE.md",
	"agents/voyage/support/clients/python/agent_bus/__init__.py",
	"agents/voyage/support/clients/python/agent_bus/_version.py",
	"agents/voyage/support/clients/python/agent_bus/client.py",
	"agents/voyage/support/clients/python/agent_bus/errors.py",
	"agents/voyage/support/clients/python/agent_bus/protocol.py",
	"agents/voyage/support/clients/python/agent_bus/message.py",
	"agents/voyage/support/clients/python/agent_bus/storage.py",
	"agents/voyage/support/clients/python/agent_bus/transport.py",
	"agents/linear/agent.json", "agents/linear/env.dist",
	"agents/linear/linear.py", "agents/linear/queries.py",
	"agents/linear/LICENSE.md", "agents/linear/licenses/NOTICE.md",
	"agents/linear/support/agents/shared/metadata.py",
	"agents/linear/support/agents/shared/provider_http.py",
	"agents/linear/support/agents/VERSION", "agents/linear/support/agents/protocol.json",
	"agents/tts/agent.json", "agents/tts/env.dist", "agents/tts/CHANGELOG.md",
	"agents/tts/tts.py",
	"agents/tts/LICENSE.md",
	"agents/tts/licenses/NOTICE.md",
	"agents/tts/support/agents/shared/metadata.py",
	"agents/tts/support/agents/shared/provider_http.py",
	"agents/tts/support/agents/shared/deepgram.py",
	"agents/tts/support/agents/VERSION", "agents/tts/support/agents/protocol.json",
	"agents/say/agent.json", "agents/say/env.dist", "agents/say/CHANGELOG.md",
	"agents/say/say.py",
	"agents/say/LICENSE.md",
	"agents/say/licenses/NOTICE.md",
	"agents/say/support/agents/shared/metadata.py",
	"agents/say/support/agents/shared/provider_http.py",
	"agents/say/support/agents/shared/deepgram.py",
	"agents/say/support/agents/VERSION", "agents/say/support/agents/protocol.json",
	"agents/transcribe/agent.json", "agents/transcribe/env.dist", "agents/transcribe/CHANGELOG.md",
	"agents/transcribe/transcribe.py",
	"agents/transcribe/LICENSE.md",
	"agents/transcribe/licenses/NOTICE.md",
	"agents/transcribe/support/agents/shared/metadata.py",
	"agents/transcribe/support/agents/shared/provider_http.py",
	"agents/transcribe/support/agents/shared/deepgram.py",
	"agents/transcribe/support/agents/VERSION", "agents/transcribe/support/agents/protocol.json",
	"agents/rag/rag.py",
	"agents/rag/rules.py",
	"agents/rag/core.py",
	"agents/rag/namespaces.py",
	"agents/rag/bulk.py",
	"agents/rag/chunks.py",
	"agents/rag/prompts.py",
	"agents/rag/blocks.py",
	"agents/rag/agent.json", "agents/rag/agent.webp",
	"agents/rag/env.dist",
	"agents/rag/CHANGELOG.md",
	"agents/rag/config.json.dist",
	"agents/rag/LICENSE.md",
	"agents/rag/licenses/NOTICE.md",
	"agents/rag/support/agents/shared/metadata.py",
	"agents/rag/support/clients/LICENSE.md",
	"agents/rag/support/internal/version/VERSION", "agents/rag/support/agents/VERSION", "agents/rag/support/agents/protocol.json",
	"agents/rag/support/clients/python/agent_bus/__init__.py",
	"agents/rag/support/clients/python/agent_bus/_version.py",
	"agents/rag/support/clients/python/agent_bus/client.py",
	"agents/rag/support/clients/python/agent_bus/errors.py",
	"agents/rag/support/clients/python/agent_bus/protocol.py",
	"agents/rag/support/clients/python/agent_bus/message.py",
	"agents/rag/support/clients/python/agent_bus/storage.py",
	"agents/rag/support/clients/python/agent_bus/transport.py",
	"agents/shared/mail_oauth.py",
	"agents/shared/mail.py",
	"agents/fetch/LICENSE.md",
	"agents/fetch/licenses/NOTICE.md",
	"agents/fetch/agent.json", "agents/fetch/agent.webp",
	"agents/fetch/env.dist",
	"agents/fetch/fetch.py",
	"agents/fetch/worker.py",
	"agents/fetch/policy.py",
	"agents/fetch/transport.py",
	"agents/fetch/extract.py",
	"agents/fetch/support/agents/shared/metadata.py",
	"agents/fetch/support/agents/VERSION", "agents/fetch/support/agents/protocol.json",
	"agents/webhook/LICENSE.md",
	"agents/webhook/licenses/NOTICE.md",
	"agents/webhook/agent.json", "agents/webhook/agent.webp",
	"agents/webhook/config.json.dist",
	"agents/webhook/env.dist",
	"agents/webhook/incoming.py",
	"agents/webhook/outgoing.py",
	"agents/webhook/rules.py",
	"agents/webhook/support/agents/shared/envfile.py",
	"agents/webhook/support/agents/shared/metadata.py",
	"agents/webhook/support/clients/LICENSE.md",
	"agents/webhook/support/clients/python/agent_bus/__init__.py",
	"agents/webhook/support/clients/python/agent_bus/_version.py",
	"agents/webhook/support/clients/python/agent_bus/client.py",
	"agents/webhook/support/clients/python/agent_bus/errors.py",
	"agents/webhook/support/clients/python/agent_bus/protocol.py",
	"agents/webhook/support/clients/python/agent_bus/message.py",
	"agents/webhook/support/clients/python/agent_bus/storage.py",
	"agents/webhook/support/clients/python/agent_bus/transport.py",
	"agents/webhook/support/internal/version/VERSION", "agents/webhook/support/agents/VERSION", "agents/webhook/support/agents/protocol.json",
	"agents/webhook/webhook.py",
	"agents/imap/imap.py",
	"agents/imap/cache.py",
	"agents/imap/folders.py",
	"agents/imap/operations.py",
	"agents/imap/mime_parts.py",
	"agents/imap/folder_watch.py", "agents/imap/folder_admin.py", "agents/imap/destructive.py",
	"agents/imap/wire.py",
	"agents/imap/budget.py",
	"agents/imap/matching.py",
	"agents/imap/senders.py",
	"agents/imap/progress.py",
	"agents/imap/outbox.py",
	"agents/imap/publication.py",
	"agents/imap/forwarding.py",
	"agents/imap/mailbox_session.py",
	"agents/imap/agent.json", "agents/imap/agent.webp",
	"agents/imap/env.dist",
	"agents/imap/LICENSE.md",
	"agents/imap/licenses/NOTICE.md",
	"agents/imap/support/agents/shared/metadata.py",
	"agents/imap/support/agents/shared/mail.py",
	"agents/imap/support/agents/shared/mail_oauth.py",
	"agents/imap/support/agents/shared/subscriptions.py",
	"agents/imap/support/agents/shared/subscription_filters.py",
	"agents/imap/support/internal/version/VERSION", "agents/imap/support/agents/VERSION", "agents/imap/support/agents/protocol.json",
	"agents/imap/support/clients/LICENSE.md",
	"agents/imap/support/clients/python/agent_bus/__init__.py",
	"agents/imap/support/clients/python/agent_bus/_version.py",
	"agents/imap/support/clients/python/agent_bus/client.py",
	"agents/imap/support/clients/python/agent_bus/errors.py",
	"agents/imap/support/clients/python/agent_bus/protocol.py",
	"agents/imap/support/clients/python/agent_bus/message.py",
	"agents/imap/support/clients/python/agent_bus/storage.py",
	"agents/imap/support/clients/python/agent_bus/transport.py",
	"agents/eventlog/agent.json", "agents/eventlog/agent.webp",
	"agents/eventlog/eventlog.py",
	"agents/eventlog/env.dist",
	"agents/eventlog/config.json.dist",
	"agents/eventlog/LICENSE.md",
	"agents/eventlog/licenses/NOTICE.md",
	"agents/eventlog/support/agents/shared/metadata.py",
	"agents/eventlog/support/agents/shared/event_rings.py",
	"agents/eventlog/support/agents/shared/subscriptions.py",
	"agents/eventlog/support/agents/shared/subscription_filters.py",
	"agents/eventlog/support/clients/LICENSE.md",
	"agents/eventlog/support/internal/version/VERSION", "agents/eventlog/support/agents/VERSION", "agents/eventlog/support/agents/protocol.json",
	"agents/eventlog/support/clients/python/agent_bus/__init__.py",
	"agents/eventlog/support/clients/python/agent_bus/_version.py",
	"agents/eventlog/support/clients/python/agent_bus/client.py",
	"agents/eventlog/support/clients/python/agent_bus/errors.py",
	"agents/eventlog/support/clients/python/agent_bus/protocol.py",
	"agents/eventlog/support/clients/python/agent_bus/message.py",
	"agents/eventlog/support/clients/python/agent_bus/storage.py",
	"agents/eventlog/support/clients/python/agent_bus/transport.py",
	"agents/dbsync/agent.json", "agents/dbsync/agent.webp",
	"agents/dbsync/dbsync.py",
	"agents/dbsync/settings.py",
	"agents/dbsync/statements.py",
	"agents/dbsync/env.dist",
	"agents/dbsync/config.json.dist",
	"agents/dbsync/LICENSE.md",
	"agents/dbsync/licenses/NOTICE.md",
	"agents/dbsync/support/agents/shared/metadata.py",
	"agents/dbsync/support/agents/shared/change_sync.py",
	"agents/dbsync/support/agents/shared/subscriptions.py",
	"agents/dbsync/support/agents/shared/subscription_filters.py",
	"agents/dbsync/support/clients/LICENSE.md",
	"agents/dbsync/support/internal/version/VERSION",
	"agents/dbsync/support/agents/VERSION", "agents/dbsync/support/agents/protocol.json",
	"agents/dbsync/support/clients/python/agent_bus/__init__.py",
	"agents/dbsync/support/clients/python/agent_bus/_version.py",
	"agents/dbsync/support/clients/python/agent_bus/client.py",
	"agents/dbsync/support/clients/python/agent_bus/errors.py",
	"agents/dbsync/support/clients/python/agent_bus/protocol.py",
	"agents/dbsync/support/clients/python/agent_bus/message.py",
	"agents/dbsync/support/clients/python/agent_bus/storage.py",
	"agents/dbsync/support/clients/python/agent_bus/transport.py",
	"agents/filescan/agent.json", "agents/filescan/agent.webp",
	"agents/filescan/filescan.py",
	"agents/filescan/settings.py",
	"agents/filescan/scan.py",
	"agents/filescan/watch.py",
	"agents/filescan/path_filter.py",
	"agents/filescan/env.dist",
	"agents/filescan/config.json.dist",
	"agents/filescan/LICENSE.md",
	"agents/filescan/licenses/NOTICE.md",
	"agents/filescan/support/agents/shared/metadata.py",
	"agents/filescan/support/agents/shared/change_sync.py",
	"agents/filescan/support/agents/shared/subscriptions.py",
	"agents/filescan/support/agents/shared/subscription_filters.py",
	"agents/filescan/support/clients/LICENSE.md",
	"agents/filescan/support/internal/version/VERSION",
	"agents/filescan/support/agents/VERSION", "agents/filescan/support/agents/protocol.json",
	"agents/filescan/support/clients/python/agent_bus/__init__.py",
	"agents/filescan/support/clients/python/agent_bus/_version.py",
	"agents/filescan/support/clients/python/agent_bus/client.py",
	"agents/filescan/support/clients/python/agent_bus/errors.py",
	"agents/filescan/support/clients/python/agent_bus/protocol.py",
	"agents/filescan/support/clients/python/agent_bus/message.py",
	"agents/filescan/support/clients/python/agent_bus/storage.py",
	"agents/filescan/support/clients/python/agent_bus/transport.py",
	"agents/shared/event_rings.py",
	"agents/shared/change_sync.py",
	"agents/shared/subscriptions.py",
	"agents/shared/subscription_filters.py",
	"agents/smtp/agent.json", "agents/smtp/agent.webp",
	"agents/smtp/env.dist",
	"agents/smtp/smtp.py",
	"agents/smtp/LICENSE.md",
	"agents/smtp/licenses/NOTICE.md",
	"agents/smtp/support/agents/shared/metadata.py",
	"agents/smtp/support/agents/shared/mail_oauth.py",
	"agents/smtp/support/agents/shared/mail.py",
	"agents/smtp/support/agents/VERSION", "agents/smtp/support/agents/protocol.json",
	"agents/qdrant/agent.json", "agents/qdrant/agent.webp",
	"agents/qdrant/env.dist",
	"agents/qdrant/qdrant.py",
	"agents/qdrant/LICENSE.md",
	"agents/qdrant/licenses/NOTICE.md",
	"agents/qdrant/support/agents/shared/metadata.py",
	"agents/qdrant/support/agents/shared/provider_http.py",
	"agents/qdrant/support/agents/VERSION", "agents/qdrant/support/agents/protocol.json",
	"agents/ai/agent.json", "agents/ai/agent.webp",
	"agents/ai/env.dist",
	"agents/ai/ai.py", "agents/ai/batch.py",
	"agents/ai/LICENSE.md",
	"agents/ai/licenses/NOTICE.md",
	"agents/ai/support/agents/shared/metadata.py", "agents/ai/support/agents/shared/batch_job.py", "agents/ai/support/agents/shared/batch_runner.py", "agents/ai/support/agents/VERSION", "agents/ai/support/agents/protocol.json", "agents/ai/support/internal/version/VERSION",
	"agents/ai/support/clients/LICENSE.md",
	"agents/ai/support/clients/python/agent_bus/__init__.py",
	"agents/ai/support/clients/python/agent_bus/_version.py",
	"agents/ai/support/clients/python/agent_bus/client.py",
	"agents/ai/support/clients/python/agent_bus/errors.py",
	"agents/ai/support/clients/python/agent_bus/protocol.py",
	"agents/ai/support/clients/python/agent_bus/message.py",
	"agents/ai/support/clients/python/agent_bus/storage.py",
	"agents/ai/support/clients/python/agent_bus/transport.py",
	"agents/sms-telnyx/support/agents/shared/metadata.py", "agents/sms-telnyx/support/agents/VERSION", "agents/sms-telnyx/support/agents/protocol.json",
	"agents/sms-telnyx/agent.json", "agents/sms-telnyx/agent.webp", "agents/sms-telnyx/env.dist", "agents/sms-telnyx/sms.py", "agents/sms-telnyx/LICENSE.md", "agents/sms-telnyx/licenses/NOTICE.md",
	"agents/db/support/agents/shared/metadata.py", "agents/db/support/agents/shared/provider_http.py", "agents/db/support/agents/VERSION", "agents/db/support/agents/protocol.json",
	"agents/db/agent.json", "agents/db/agent.webp", "agents/db/env.dist", "agents/db/db.py", "agents/db/NOTICE", "agents/db/LICENSE.md", "agents/db/licenses/NOTICE.md",
	// One file of each vendored driver proves it is there; the rest of agents/db/support/lib is a vendored tree.
	"agents/db/support/lib/pymysql/__init__.py", "agents/db/support/lib/psycopg/__init__.py", "agents/db/support/lib/psycopg_binary/__init__.py",
	"agents/debug/agent.json",
	"agents/debug/licenses/NOTICE.md",
	"agents/debug/env.dist",
	"agents/debug/debug.py",
	"agents/shared/metadata.py", "agents/shared/envfile.py",
	"agents/LICENSE.md",
	"agents/licenses/NOTICE.md",
	"agents/standalone/install.py",
	"agents/standalone/systemd/agent.json", "agents/standalone/systemd/agent.webp",
	"agents/standalone/systemd/env.dist",
	"agents/standalone/systemd/systemd.py",
	"agents/standalone/systemd/install.py",
	"agents/standalone/server-info/agent.json", "agents/standalone/server-info/agent.webp",
	"agents/standalone/server-info/env.dist",
	"agents/standalone/server-info/server-info.py",
	"agents/standalone/server-info/install.sh",
	"agents/standalone/git/agent.json", "agents/standalone/git/agent.webp",
	"agents/standalone/git/env.dist",
	"agents/standalone/git/git_agent.py",
	"agents/standalone/git/install.py",
	"agents/standalone/git/autopull.py",
	"agents/standalone/tmux-sessions/agent.json", "agents/standalone/tmux-sessions/agent.webp", "agents/standalone/tmux-sessions/config.json.dist",
	"agents/standalone/tmux-sessions/sessions.py",
	"agents/standalone/tmux-sessions/install.py", "agents/standalone/tmux-sessions/package.sh", "agents/package-tree.sh",
	"agents/standalone/logwatch/agent.json", "agents/standalone/logwatch/agent.webp",
	"agents/standalone/logwatch/env.dist",
	"agents/standalone/logwatch/logwatch.py",
	"agents/standalone/logwatch/install.py",
	"agents/standalone/logwatch/cleaning.py",
	"agents/standalone/logwatch/filters.py",
	"agents/standalone/logwatch/watcher.py",
	"clients/LICENSE.md",
	"clients/python/agent_bus/__init__.py",
	"clients/python/agent_bus/_version.py",
	"clients/python/agent_bus/client.py",
	"clients/python/agent_bus/errors.py",
	"clients/python/agent_bus/protocol.py",
	"clients/python/agent_bus/message.py",
	"clients/python/agent_bus/storage.py",
	"clients/python/agent_bus/transport.py",
}

func fixtureBundle(t *testing.T, suffix string) string {
	return fixtureBundleVersion(t, version.String, suffix)
}

func fixtureBundleVersion(t *testing.T, bundleVersion, suffix string) string {
	t.Helper()
	return fixtureBundleInventory(t, bundleVersion, suffix, bundleFiles)
}

func fixtureBundleInventory(t *testing.T, bundleVersion, suffix string, names []string) string {
	t.Helper()
	root := t.TempDir()
	var lines []string
	for _, name := range names {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		body := []byte("artifact " + name + " " + suffix + "\n")
		if name == "internal/version/VERSION" {
			body = []byte(bundleVersion + "\n")
		}
		mode := os.FileMode(0o644)
		if executableFiles[name] {
			mode = 0o755
		}
		if err := os.WriteFile(filepath.Join(root, name), body, mode); err != nil {
			t.Fatal(err)
		}
		h := sha256.Sum256(body)
		lines = append(lines, fmt.Sprintf("%x  %s", h, name))
	}
	sort.Strings(lines)
	if err := os.WriteFile(filepath.Join(root, "MANIFEST.sha256"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestInstalledRollbackBundleMayHaveThePreviousVersion(t *testing.T) {
	root := fixtureBundleVersion(t, "0.5.68", "old")
	if _, err := checkBundle(root); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("incoming old-version bundle: %v", err)
	}
	b, err := checkBundleVersion(root, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(b.releaseID, "0.5.68-") {
		t.Fatalf("rollback release id=%s", b.releaseID)
	}
}

func withInstallPaths(t *testing.T) (root, bin string) {
	t.Helper()
	oldRoot, oldBin := installRoot, installBin
	base := t.TempDir()
	installRoot, installBin = filepath.Join(base, "lib"), filepath.Join(base, "bin")
	t.Cleanup(func() { installRoot, installBin = oldRoot, oldBin })
	return installRoot, installBin
}

func testBundleInstallDoesNotCopyQuarantine(t *testing.T, attribute string, absent error, skipUnsupported bool) {
	t.Helper()
	root, _ := withInstallPaths(t)
	source := fixtureBundle(t, "quarantine")
	bundle, err := checkBundle(source)
	if err != nil {
		t.Fatal(err)
	}
	value := []byte("0081;00000000;AgentBus test;")
	files := append(bundle.files(), "MANIFEST.sha256")
	for _, name := range files {
		path := filepath.Join(source, name)
		if err := unix.Setxattr(path, attribute, value, 0); err != nil {
			if skipUnsupported && (errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES)) {
				t.Skipf("fixture filesystem refuses user xattrs at %s: %v", path, err)
			}
			t.Fatalf("set %s on %s: %v", attribute, path, err)
		}
	}
	if _, err := installBundle(bundle); err != nil {
		t.Fatal(err)
	}
	installed := filepath.Join(root, "releases", bundle.releaseID)
	for _, name := range files {
		path := filepath.Join(installed, name)
		if _, err := unix.Getxattr(path, attribute, nil); !errors.Is(err, absent) {
			t.Fatalf("installed %s must have no %s: got %v, want %v", name, attribute, err, absent)
		}
		valueAfter := make([]byte, len(value))
		n, err := unix.Getxattr(filepath.Join(source, name), attribute, valueAfter)
		if err != nil || n != len(value) || !slices.Equal(valueAfter, value) {
			t.Fatalf("source %s lost or changed its %s: got %q, %v", name, attribute, valueAfter, err)
		}
	}
}

func TestBundleMustBeCompleteBeforeInstallation(t *testing.T) {
	if !slices.Equal(bundleFiles, requiredBundleContract) {
		t.Fatalf("bundle contract=%q, want %q", bundleFiles, requiredBundleContract)
	}
	root := fixtureBundle(t, "complete")
	if err := os.Remove(filepath.Join(root, "agent-bus-ts")); err != nil {
		t.Fatal(err)
	}
	if _, err := checkBundle(root); err == nil || !strings.Contains(err.Error(), "agent-bus-ts") {
		t.Fatalf("missing compiled MCP face: %v", err)
	}
}

func TestIncomingBundleRequiresTheCurrentManifestInventory(t *testing.T) {
	const missing = "agents/linear/agent.json"
	names := slices.DeleteFunc(slices.Clone(bundleFiles), func(name string) bool { return name == missing })
	root := fixtureBundleInventory(t, version.String, "incoming", names)
	if _, err := checkBundle(root); err == nil || !strings.Contains(err.Error(), missing+" is not in MANIFEST.sha256") {
		t.Fatalf("incoming release with an incomplete manifest: %v", err)
	}
}

func TestReleaseRequiresExecutableChannelButOlderRollbackDoesNot(t *testing.T) {
	const name = "agent-bus-mcp"
	root := fixtureBundle(t, "channel-mode")
	if err := os.Chmod(filepath.Join(root, name), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := checkBundle(root); err == nil || !strings.Contains(err.Error(), "artifact "+name+" is not executable") {
		t.Fatalf("incoming release with a non-executable channel: %v", err)
	}
	names := slices.DeleteFunc(slices.Clone(bundleFiles), func(file string) bool { return file == name })
	root = fixtureBundleInventory(t, "0.5.68", "old-without-channel", names)
	if _, err := validateBundle(root, "0.5.68", true); err != nil {
		t.Fatalf("rollback of a release that predates the wrapper: %v", err)
	}
}

func TestBundleRejectsDamagedAndNonExecutableArtifacts(t *testing.T) {
	root := fixtureBundle(t, "damage")
	if err := os.WriteFile(filepath.Join(root, "agent-bus-ts"), []byte("changed"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := checkBundle(root); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("damaged face: %v", err)
	}

	root = fixtureBundle(t, "mode")
	if err := os.Chmod(filepath.Join(root, "agent-busd"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := checkBundle(root); err == nil || !strings.Contains(err.Error(), "not executable") {
		t.Fatalf("non-executable daemon: %v", err)
	}
}

func TestBundleManifestIsAnExactAllowlist(t *testing.T) {
	root := fixtureBundle(t, "extra")
	extra := []byte("not installed\n")
	h := sha256.Sum256(extra)
	f, err := os.OpenFile(filepath.Join(root, "MANIFEST.sha256"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintf(f, "%x  extra-file\n", h); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "extra-file"), extra, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := checkBundle(root); err == nil || !strings.Contains(err.Error(), "not a release artifact") {
		t.Fatalf("extra manifest entry: %v", err)
	}
}

// The db drivers are a vendored tree: a listed file under it is accepted by its
// prefix and checked against the manifest, an unlisted one refuses the bundle,
// and the prefix admits nothing outside that tree.
func TestVendoredTreeIsCheckedFileByFile(t *testing.T) {
	appendArtifact := func(t *testing.T, root, name string, body []byte, listed bool) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), body, 0o644); err != nil {
			t.Fatal(err)
		}
		if !listed {
			return
		}
		f, err := os.OpenFile(filepath.Join(root, "MANIFEST.sha256"), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := fmt.Fprintf(f, "%x  %s\n", sha256.Sum256(body), name); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("listed", func(t *testing.T) {
		root := fixtureBundle(t, "vendored")
		appendArtifact(t, root, "agents/db/support/lib/psycopg/sql.py", []byte("driver\n"), true)
		if _, err := checkBundle(root); err != nil {
			t.Fatalf("a listed vendored file was refused: %v", err)
		}
	})
	t.Run("changed", func(t *testing.T) {
		root := fixtureBundle(t, "vendored")
		appendArtifact(t, root, "agents/db/support/lib/psycopg/sql.py", []byte("driver\n"), true)
		if err := os.WriteFile(filepath.Join(root, "agents/db/support/lib/psycopg/sql.py"), []byte("changed\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := checkBundle(root); err == nil || !strings.Contains(err.Error(), "does not match MANIFEST.sha256") {
			t.Fatalf("a changed vendored file: %v", err)
		}
	})
	t.Run("unlisted", func(t *testing.T) {
		root := fixtureBundle(t, "vendored")
		appendArtifact(t, root, "agents/db/support/lib/psycopg/extra.py", []byte("planted\n"), false)
		if _, err := checkBundle(root); err == nil || !strings.Contains(err.Error(), "agents/db/support/lib/psycopg/extra.py is not in MANIFEST.sha256") {
			t.Fatalf("an unlisted vendored file: %v", err)
		}
	})
	t.Run("outside the tree", func(t *testing.T) {
		root := fixtureBundle(t, "vendored")
		appendArtifact(t, root, "agents/db/support/libextra.py", []byte("planted\n"), true)
		if _, err := checkBundle(root); err == nil || !strings.Contains(err.Error(), "not a release artifact") {
			t.Fatalf("a file beside the vendored tree: %v", err)
		}
	})
}

// A macOS full archive carries tools/tmux: it is checked, installed and
// stays runnable; an archive without it is still complete.
func TestBundleCarriesTheOptionalTmux(t *testing.T) {
	withInstallPaths(t)
	bundle, err := checkBundle(fixtureBundleInventory(t, version.String, "tmux", append(slices.Clone(bundleFiles), "tools/tmux")))
	if err != nil {
		t.Fatalf("archive with tools/tmux: %v", err)
	}
	current, err := installBundle(bundle)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(current, "tools", "tmux"))
	if err != nil || info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("installed tools/tmux = %v, %v; want a runnable file", info, err)
	}
	if _, err := checkBundle(fixtureBundle(t, "plain")); err != nil {
		t.Fatalf("archive without tools/tmux: %v", err)
	}
}

// The web face's tree rides along: every file under web/ the manifest names
// is checked and installed, and a changed one is refused.
func TestWebSourcesAreInstalledAndChecked(t *testing.T) {
	withInstallPaths(t)
	root := fixtureBundle(t, "web")
	src := []byte("export const x = 1;\n")
	if err := os.WriteFile(filepath.Join(root, "web", "config.ts"), src, 0o644); err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256(src)
	f, err := os.OpenFile(filepath.Join(root, "MANIFEST.sha256"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(f, "%x  web/config.ts\n", h)
	f.Close()
	b, err := checkBundle(root)
	if err != nil {
		t.Fatal(err)
	}
	installed, err := installBundle(b)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(installed, "web", "config.ts")); err != nil || string(got) != string(src) {
		t.Fatalf("web/config.ts was not installed: %q %v", got, err)
	}
	if err := os.WriteFile(filepath.Join(root, "web", "config.ts"), []byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := checkBundle(root); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("a changed web source: %v", err)
	}
}

func TestInstallBundleSwitchesOneCompleteReleaseAndIsIdempotent(t *testing.T) {
	root, bin := withInstallPaths(t)
	b, err := checkBundle(fixtureBundle(t, "first"))
	if err != nil {
		t.Fatal(err)
	}
	current, err := installBundle(b)
	if err != nil {
		t.Fatal(err)
	}
	if current != filepath.Join(root, "current") {
		t.Fatalf("current=%s", current)
	}
	target, err := os.Readlink(current)
	if err != nil || target != filepath.Join("releases", b.releaseID) {
		t.Fatalf("current target=%q err=%v", target, err)
	}
	info, err := os.Stat(filepath.Join(root, "releases", b.releaseID))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Fatalf("release mode=%v", info.Mode().Perm())
	}
	for name, want := range commandLinks() {
		got, err := os.Readlink(filepath.Join(bin, name))
		if err != nil || got != want {
			t.Errorf("%s target=%q want=%q err=%v", name, got, want, err)
		}
	}
	if _, err := installBundle(b); err != nil {
		t.Fatalf("identical current-format setup: %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(root, "releases"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("release entries=%d err=%v", len(entries), err)
	}
}

func TestDifferentBundleRequiresExplicitUpgradeSelection(t *testing.T) {
	root, _ := withInstallPaths(t)
	first, err := checkBundle(fixtureBundle(t, "first"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := checkBundle(fixtureBundle(t, "second"))
	if err != nil {
		t.Fatal(err)
	}
	if first.releaseID == second.releaseID {
		t.Fatal("different bundle got the same release id")
	}
	if _, err := installBundle(first); err != nil {
		t.Fatal(err)
	}
	if _, err := installBundle(second); err == nil || !strings.Contains(err.Error(), "--upgrade") {
		t.Fatalf("ordinary setup selected a different release: %v", err)
	}
	target, err := os.Readlink(filepath.Join(root, "current"))
	if err != nil || target != filepath.Join("releases", first.releaseID) {
		t.Fatalf("current target=%q err=%v", target, err)
	}
	if _, err := stageBundle(second); err != nil {
		t.Fatal(err)
	}
	if _, err := selectBundle(second.releaseID); err != nil {
		t.Fatal(err)
	}
	target, err = os.Readlink(filepath.Join(root, "current"))
	if err != nil || target != filepath.Join("releases", second.releaseID) {
		t.Fatalf("upgrade target=%q err=%v", target, err)
	}
}

func TestDamagedExistingReleaseIsNeverSelectedAgain(t *testing.T) {
	root, _ := withInstallPaths(t)
	b, err := checkBundle(fixtureBundle(t, "installed"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := installBundle(b); err != nil {
		t.Fatal(err)
	}
	damaged := filepath.Join(root, "releases", b.releaseID, "agent-bus-ts")
	if err := os.WriteFile(damaged, []byte("damaged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := installBundle(b); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Fatalf("damaged installed release: %v", err)
	}
}

func TestCommandCollisionLeavesReleaseUnselected(t *testing.T) {
	root, bin := withInstallPaths(t)
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "agent-bus"), []byte("unrelated"), 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := checkBundle(fixtureBundle(t, "collision"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := installBundle(b); err == nil || !strings.Contains(err.Error(), "unrelated command") {
		t.Fatalf("collision err=%v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "current")); !os.IsNotExist(err) {
		t.Fatalf("current exists after collision: %v", err)
	}
}

// Old Go-web and JavaScript bundles lack the binaries needed for rollback.
func TestObsoleteReleaseLayoutIsNotARecoveryTarget(t *testing.T) {
	old := func(t *testing.T, drop string) string {
		t.Helper()
		root := t.TempDir()
		var lines []string
		names := []string{"agent-bus", "agent-busd", "agent-bus-admin", "agent-bus-setup", "agent-bus-token", "agent-bus-web",
			".claude-plugin/marketplace.json", "plugin/.claude-plugin/plugin.json", "plugin/channel.ts", "plugin/commands/ls.md", "plugin/commands/send.md",
			"mcp/server.js", "launchers/launcher.js", "internal/version/VERSION", "LICENSE.md", "licenses/NOTICE.md", "INSTALL.md"}
		for _, name := range names {
			if name == drop {
				continue
			}
			body := []byte("old " + name + "\n")
			if name == "internal/version/VERSION" {
				body = []byte("0.8.27\n")
			}
			if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, name), body, 0o755); err != nil {
				t.Fatal(err)
			}
			lines = append(lines, fmt.Sprintf("%x  %s", sha256.Sum256(body), name))
		}
		if err := os.WriteFile(filepath.Join(root, "MANIFEST.sha256"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return root
	}
	for _, drop := range []string{"", "agent-busd"} {
		if _, err := validateBundle(old(t, drop), "", true); err == nil {
			t.Fatal("obsolete package layout accepted for recovery")
		}
	}
}

// Every bundled runner package's command is installed executable: setup
// writes everything else 0644, and a runner cannot start a 0644 script.
func TestEveryBundledAgentCommandIsInstalledExecutable(t *testing.T) {
	checked := 0
	for _, name := range bundleFiles {
		parts := strings.Split(name, "/")
		if len(parts) != 3 || parts[0] != "agents" || parts[2] != "agent.json" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("../..", name))
		if err != nil {
			t.Fatal(err)
		}
		var m struct{ Command string }
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !strings.HasPrefix(m.Command, "./") {
			continue
		}
		script := "agents/" + parts[1] + "/" + strings.TrimPrefix(strings.Fields(m.Command)[0], "./")
		if !slices.Contains(bundleFiles, script) {
			continue // built into another file, such as slack.ts into slack.js
		}
		if !executableFiles[script] {
			t.Errorf("%s runs %s, which setup would install 0644", name, script)
		}
		checked++
	}
	if checked < 8 {
		t.Fatalf("checked only %d packages", checked)
	}
}

// J215: setup's install writes are public whatever the caller's umask. Under
// sudo with umask 077 the manifest was 0600 and, on macOS, the links
// lrwx------, which macOS applies to readlink, so another account could not
// resolve them. Linux symlinks are always 0777; macOS's follow the umask.
func TestInstallWritesArePublicUnderAPrivateUmask(t *testing.T) {
	root, bin := withInstallPaths(t)
	b, err := checkBundle(fixtureBundle(t, "first"))
	if err != nil {
		t.Fatal(err)
	}
	caller := syscall.Umask(0o077)
	defer syscall.Umask(caller)
	if _, err := installBundle(b); err != nil {
		t.Fatal(err)
	}
	if got := syscall.Umask(0o077); got != 0o077 {
		t.Fatalf("the caller's umask was not restored: %03o", got)
	}
	manifest := filepath.Join(root, "releases", b.releaseID, "MANIFEST.sha256")
	if info, err := os.Stat(manifest); err != nil || info.Mode().Perm() != 0o644 {
		t.Fatalf("MANIFEST.sha256 under umask 077: %v %v", info.Mode().Perm(), err)
	}
	links := []string{filepath.Join(root, "current")}
	for name := range commandLinks() {
		links = append(links, filepath.Join(bin, name))
	}
	for _, link := range links {
		info, err := os.Lstat(link)
		if err != nil || info.Mode()&os.ModeSymlink == 0 || info.Mode().Perm()&0o055 != 0o055 {
			t.Errorf("%s under umask 077: %v %v", link, info.Mode(), err)
		}
	}
}
