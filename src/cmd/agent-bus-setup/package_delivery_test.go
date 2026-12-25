package main

import (
	"archive/tar"
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Run the real packager against a build fixture independent of bundleFiles:
// deriving both sides from that list would hide delivery disagreements.
func TestPackagerOutputIsAcceptedBySetup(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	if err := os.MkdirAll(filepath.Join(src, "internal/version"), 0700); err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile("../../package.sh")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(src, "package.sh"), script, 0700); err != nil {
		t.Fatal(err)
	}
	files := []string{"agent-bus", "agent-busd", "agent-bus-admin", "agent-bus-runner", "agent-bus-setup", "agent-bus-token", "web/server.ts", "web/agent-bus-web.service", "web/agent-bus-admin-mcp.service", ".claude-plugin/marketplace.json", "plugin/.claude-plugin/plugin.json", "plugin/channel.ts", "mcp/tags.ts", "plugin/commands/ls.md", "plugin/commands/send.md",
		"plugin/skills/add-agent/SKILL.md", "plugin/skills/create-mount/SKILL.md", "plugin/skills/diagnose-offline-agent/SKILL.md",
		"plugin/skills/rotate-secret/SKILL.md", "plugin/skills/set-up-bundled-agent/SKILL.md",
		"agent-bus-ts", "agent-bus-mcp", "launchers/ab-claude", "launchers/ab-codex", "launchers/ab-opencode", "launchers/ab-agy", "LICENSE.md", "licenses/NOTICE.md", "INSTALL.md",
		"INSTALL-linux.md", "INSTALL-macos-user.md", "INSTALL-macos.md"}
	files = append(files, []string{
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
		"agents/db/support/lib/pymysql/__init__.py", "agents/db/support/lib/psycopg/__init__.py", "agents/db/support/lib/psycopg_binary/__init__.py",
		// A vendored file beyond the named markers, accepted by its tree's prefix.
		"agents/db/support/lib/psycopg/sql.py",
		"agents/debug/agent.json",
		"agents/debug/licenses/NOTICE.md",
		"agents/debug/env.dist",
		"agents/debug/debug.py",
		"agents/shared/metadata.py", "agents/shared/envfile.py",
		"agents/LICENSE.md",
		"agents/VERSION", "agents/protocol.json",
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
	}...)
	build := "#!/bin/bash\nset -eu\nroot=$1\nprintf 'packaging agents\\n'\n"
	for _, name := range files {
		build += "mkdir -p \"$root/" + filepath.Dir(name) + "\"\nprintf fixture > \"$root/" + name + "\"\nchmod 755 \"$root/" + name + "\"\n"
	}
	build += "mkdir -p \"$root/internal/version\"\nprintf '0.0.1\\n' > \"$root/internal/version/VERSION\"\n"
	build += "mkdir -p \"$root/internal/capabilities\"\nprintf '{}' > \"$root/internal/capabilities/capabilities.json\"\n"
	if err = os.WriteFile(filepath.Join(src, "build.sh"), []byte(build), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(src, "internal/version/VERSION"), []byte("0.0.1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "package.sh")
	cmd.Dir = src
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("package: %v: %s", err, out)
	}
	outputs := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(outputs) != 4 {
		t.Fatalf("expected both archives and their checksums: %q", outputs)
	}
	archive := outputs[0]
	unpack := filepath.Join(root, "unpack")
	if err = os.Mkdir(unpack, 0700); err != nil {
		t.Fatal(err)
	}
	if out, err = exec.Command("tar", "-xzf", archive, "-C", unpack).CombinedOutput(); err != nil {
		t.Fatalf("unpack: %v: %s", err, out)
	}
	entries, err := os.ReadDir(unpack)
	if err != nil || len(entries) != 1 {
		t.Fatalf("unpacked: %v %v", entries, err)
	}
	if _, err = checkBundleVersion(filepath.Join(unpack, entries[0].Name()), "0.0.1"); err != nil {
		t.Fatalf("packager and installer disagree: %v", err)
	}
	client := outputs[2]
	clientDir := strings.TrimSuffix(filepath.Base(client), ".tar.gz")
	channel, err := exec.Command("tar", "-xOzf", client, clientDir+"/agent-bus-mcp").CombinedOutput()
	if err != nil || string(channel) != "fixture" {
		t.Fatalf("client archive channel executable: %v: %s", err, channel)
	}
	for _, name := range files {
		if !strings.HasPrefix(name, "plugin/skills/") {
			continue
		}
		body, err := exec.Command("tar", "-xOzf", client, clientDir+"/"+name).CombinedOutput()
		if err != nil || string(body) != "fixture" {
			t.Errorf("client archive skill %s: %v: %s", name, err, body)
		}
	}
}

func TestReleaseArchiveIncludesTheBuildNotice(t *testing.T) {
	script, err := os.ReadFile("../../release.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(script), "\n") {
		if strings.Contains(line, "archive '$commit'") {
			// These are the arguments passed to git archive by release.sh.
			args := strings.Split(strings.Split(line, "archive '$commit' ")[1], " | tar")[0]
			root := t.TempDir()
			run := func(args ...string) []byte {
				t.Helper()
				cmd := exec.Command("git", args...)
				cmd.Dir = root
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("git %v: %v: %s", args, err, out)
				}
				return out
			}
			run("init", "-q")
			for _, dir := range []string{"src", "licenses"} {
				if err := os.Mkdir(filepath.Join(root, dir), 0700); err != nil {
					t.Fatal(err)
				}
			}
			for _, name := range []string{"src/build.sh", "LICENSE.md", "licenses/NOTICE.md"} {
				if err := os.WriteFile(filepath.Join(root, name), []byte("fixture"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			run("add", "src", "LICENSE.md", "licenses/NOTICE.md")
			run("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "fixture")
			archiveArgs := append([]string{"archive", "HEAD"}, strings.Fields(args)...)
			reader := tar.NewReader(bytes.NewReader(run(archiveArgs...)))
			for {
				header, err := reader.Next()
				if err != nil {
					break
				}
				if header.Name == "licenses/NOTICE.md" {
					return
				}
			}
			t.Fatal("release archive omits licenses/NOTICE.md required by build.sh")
			return
		}
	}
	t.Fatal("release archive command not found")
}
