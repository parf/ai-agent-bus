package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"github.com/parf/ai-agent-bus/internal/version"
)

// The system install's release root and command-link folder. A layout that
// names neither uses these, read at the time of each call.
var (
	installRoot = "/usr/local/lib/agent-bus"
	installBin  = "/usr/local/bin"
)

// releasePaths is where one install keeps its release trees, its current
// selector and its command links. guard, when set, is asked before setup
// writes under root or bin, and refuses a target outside the install.
type releasePaths struct {
	root, bin string
	guard     func(string) error
}

func systemReleasePaths() releasePaths { return releasePaths{root: installRoot, bin: installBin} }

func (p releasePaths) check(paths ...string) error {
	if p.guard == nil {
		return nil
	}
	for _, path := range paths {
		if err := p.guard(path); err != nil {
			return err
		}
	}
	return nil
}

var bundleFiles = []string{
	"agent-bus", "agent-busd", "agent-bus-admin", "agent-bus-runner", "agent-bus-setup", "agent-bus-token", // includes the fixed SSH script, not another Go binary
	"web/server.ts", "web/agent-bus-web.service", "web/agent-bus-admin-mcp.service",
	".claude-plugin/marketplace.json", "plugin/.claude-plugin/plugin.json", "plugin/channel.ts", "mcp/tags.ts", "plugin/commands/ls.md", "plugin/commands/send.md",
	"plugin/skills/add-agent/SKILL.md", "plugin/skills/create-mount/SKILL.md", "plugin/skills/diagnose-offline-agent/SKILL.md",
	"plugin/skills/rotate-secret/SKILL.md", "plugin/skills/set-up-bundled-agent/SKILL.md",
	"agent-bus-ts",  // the compiled MCP face, launcher and web face (src/ts-main.ts)
	"agent-bus-mcp", // starts the compiled face beside the release binaries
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

var executableFiles = map[string]bool{
	"agents/standalone/git/autopull.py":            true,
	"agents/eventlog/eventlog.py":                  true,
	"agents/dbsync/dbsync.py":                      true,
	"agents/filescan/filescan.py":                  true,
	"agents/fetch/fetch.py":                        true,
	"agents/sms-telnyx/sms.py":                     true,
	"agents/db/db.py":                              true,
	"agents/standalone/tmux-sessions/sessions.py":  true,
	"agents/standalone/tmux-sessions/install.py":   true,
	"agents/standalone/tmux-sessions/package.sh":   true,
	"agents/rag/rag.py":                            true,
	"agents/webhook/webhook.py":                    true,
	"agents/imap/imap.py":                          true,
	"agents/smtp/smtp.py":                          true,
	"agents/qdrant/qdrant.py":                      true,
	"agents/voyage/voyage.py":                      true,
	"agents/bedrock/bedrock.py":                    true,
	"agents/linear/linear.py":                      true,
	"agents/say/say.py":                            true,
	"agents/tts/tts.py":                            true,
	"agents/transcribe/transcribe.py":              true,
	"agents/ai/ai.py":                              true,
	"agents/slack/slack.js":                        true,
	"agents/telegram/telegram.js":                  true,
	"agents/nc-talk/nc-talk.js":                    true,
	"agents/debug/debug.py":                        true,
	"agents/standalone/install.py":                 true,
	"agents/standalone/systemd/systemd.py":         true,
	"agents/standalone/systemd/install.py":         true,
	"agents/standalone/server-info/server-info.py": true,
	"agents/standalone/server-info/install.sh":     true,
	"agents/standalone/git/git_agent.py":           true,
	"agents/standalone/git/install.py":             true,
	"agents/standalone/logwatch/logwatch.py":       true,
	"agents/standalone/logwatch/install.py":        true,
	"agent-bus":                                    true, "agent-busd": true, "agent-bus-admin": true, "agent-bus-runner": true,
	"agent-bus-setup":     true,
	"agent-bus-token":     true, // fixed SSH shell entry; the sibling CLI carries build evidence
	"agent-bus-ts":        true, // the compiled TypeScript faces
	"agent-bus-mcp":       true,
	"launchers/ab-claude": true, "launchers/ab-codex": true, "launchers/ab-opencode": true, "launchers/ab-agy": true,
	"tools/tmux": true,
}

// vendoredTrees hold third-party code with too many files to name here. A file
// under one is a release artifact by its prefix, and every file in the tree must
// still be in MANIFEST.sha256, where it is checked like any other.
var vendoredTrees = []string{"agents/db/support/lib/"}

func inVendoredTree(name string) bool {
	for _, tree := range vendoredTrees {
		if strings.HasPrefix(name, tree) {
			return true
		}
	}
	return false
}

// checkVendoredTrees refuses a file in a vendored tree that the manifest does not name.
func checkVendoredTrees(root *os.Root, hashes map[string]string) error {
	for _, tree := range vendoredTrees {
		dir := strings.TrimSuffix(tree, "/")
		if _, err := root.Lstat(dir); errors.Is(err, os.ErrNotExist) {
			continue
		}
		err := fs.WalkDir(root.FS(), dir, func(name string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			if _, ok := hashes[name]; !ok {
				return fmt.Errorf("package artifact %s is not in MANIFEST.sha256", name)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// optionalBundleFiles may appear in a release but are not required: macOS
// full archives carry the static tmux that a user install links.
var optionalBundleFiles = map[string]bool{"tools/tmux": true}

type checkedBundle struct {
	root       string
	releaseID  string
	manifest   []byte
	fileHashes map[string]string
}

func checkBundle(root string) (checkedBundle, error) {
	b, err := checkBundleVersion(root, version.String)
	if err != nil {
		return checkedBundle{}, err
	}
	return b, nil
}

// checkBundleVersion verifies the exact current package allow-list.
func checkBundleVersion(root, expectedVersion string) (checkedBundle, error) {
	return validateBundle(root, expectedVersion, false)
}

// A rollback needs the managed command binaries, the SSH entry point and the
// version file. The rest of the inventory belongs to the installed release.
var rollbackBundleFiles = []string{
	"agent-bus", "agent-busd", "agent-bus-admin", "agent-bus-runner",
	"agent-bus-setup", "agent-bus-token", "agent-bus-ts", "internal/version/VERSION",
}

func validateBundle(path, expectedVersion string, rollback bool) (checkedBundle, error) {
	b := checkedBundle{root: path}
	root, err := os.OpenRoot(path)
	if err != nil {
		return b, err
	}
	defer root.Close()
	if _, err := bundleArtifactInfo(root, "MANIFEST.sha256", rollback); err != nil {
		return b, err
	}
	manifest, err := root.ReadFile("MANIFEST.sha256")
	if err != nil {
		return b, fmt.Errorf("package is incomplete: read MANIFEST.sha256: %w", err)
	}
	b.manifest = manifest
	b.fileHashes = make(map[string]string)
	s := bufio.NewScanner(strings.NewReader(string(manifest)))
	for s.Scan() {
		parts := strings.Fields(s.Text())
		if len(parts) != 2 || len(parts[0]) != sha256.Size*2 {
			return b, fmt.Errorf("package has an invalid manifest line: %q", s.Text())
		}
		name := strings.TrimPrefix(parts[1], "*")
		if filepath.IsAbs(name) || filepath.Clean(name) != name || strings.HasPrefix(name, "..") {
			return b, fmt.Errorf("package manifest has unsafe path %q", name)
		}
		if _, exists := b.fileHashes[name]; exists {
			return b, fmt.Errorf("package manifest repeats %s", name)
		}
		if _, err := hex.DecodeString(parts[0]); err != nil {
			return b, fmt.Errorf("package manifest has invalid digest for %s", name)
		}
		b.fileHashes[name] = strings.ToLower(parts[0])
	}
	if err := s.Err(); err != nil {
		return b, err
	}
	needed := bundleFiles
	if rollback {
		needed = rollbackBundleFiles
	}
	required := map[string]bool{}
	for _, name := range needed {
		required[name] = true
		if _, ok := b.fileHashes[name]; !ok {
			return b, fmt.Errorf("package is incomplete: %s is not in MANIFEST.sha256", name)
		}
	}
	for name := range b.fileHashes {
		if !rollback && !required[name] && !optionalBundleFiles[name] && !inVendoredTree(name) && !strings.HasPrefix(name, "web/") && !strings.HasPrefix(name, "agents/debug/") {
			return b, fmt.Errorf("package manifest names %s, which is not a release artifact", name)
		}
	}
	for _, name := range b.files() {
		want := b.fileHashes[name]
		info, err := bundleArtifactInfo(root, name, rollback)
		if err != nil {
			return b, err
		}
		if executableFiles[name] && info.Mode().Perm()&0o111 == 0 {
			return b, fmt.Errorf("package artifact %s is not executable", name)
		}
		got, err := fileSHA256(root, name)
		if err != nil {
			return b, err
		}
		if got != want {
			return b, fmt.Errorf("package artifact %s does not match MANIFEST.sha256", name)
		}
	}
	if err := checkVendoredTrees(root, b.fileHashes); err != nil {
		return b, err
	}
	v, err := root.ReadFile("internal/version/VERSION")
	if err != nil {
		return b, err
	}
	bundleVersion := strings.TrimSpace(string(v))
	if expectedVersion != "" && bundleVersion != expectedVersion {
		return b, fmt.Errorf("package version %q does not match setup %q", bundleVersion, expectedVersion)
	}
	digest := sha256.Sum256(manifest)
	b.releaseID = bundleVersion + "-" + hex.EncodeToString(digest[:])
	return b, nil
}

func bundleArtifactInfo(root *os.Root, name string, rollback bool) (os.FileInfo, error) {
	for dir := filepath.Dir(name); dir != "."; dir = filepath.Dir(dir) {
		info, err := root.Lstat(dir)
		if err != nil {
			return nil, fmt.Errorf("package is incomplete: %s: %w", name, err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("package artifact %s has a non-directory parent %s", name, dir)
		}
	}
	info, err := root.Lstat(name)
	if err != nil {
		return nil, fmt.Errorf("package is incomplete: %s: %w", name, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("package artifact %s is not a regular file", name)
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); rollback && ok && stat.Nlink != 1 {
		return nil, fmt.Errorf("package artifact %s is a hard link", name)
	}
	return info, nil
}

func fileSHA256(root *os.Root, name string) (string, error) {
	f, err := root.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func installBundle(b checkedBundle) (string, error) {
	return systemReleasePaths().installBundleChecked(b, nil)
}

func stageBundle(b checkedBundle) (string, error) { return systemReleasePaths().stageBundle(b) }
func selectBundle(releaseID string) (string, error) {
	return systemReleasePaths().selectBundle(releaseID)
}
func currentReleaseID() (string, error) { return systemReleasePaths().currentReleaseID() }
func commandLinks() map[string]string   { return systemReleasePaths().commandLinks() }
func preflightCommandLinks() error      { return systemReleasePaths().preflightCommandLinks() }
func installCommandLinks() error        { return systemReleasePaths().installCommandLinks() }

func (p releasePaths) installBundleChecked(b checkedBundle, checkExe func(string) error) (string, error) {
	if current, err := p.currentReleaseID(); err == nil && current != b.releaseID {
		return "", fmt.Errorf("release %s is already installed; use --upgrade to select %s", current, b.releaseID)
	} else if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	if checkExe != nil {
		path := filepath.Join(p.root, "releases", b.releaseID)
		if _, err := os.Lstat(path); err == nil {
			if err := checkExe(b.releaseID); err != nil {
				return "", err
			}
		} else if !os.IsNotExist(err) {
			return "", err
		}
	}
	if _, err := p.stageBundle(b); err != nil {
		return "", err
	}
	if checkExe != nil {
		if err := checkExe(b.releaseID); err != nil {
			return "", err
		}
	}
	if err := p.installCommandLinks(); err != nil {
		return "", err
	}
	return p.selectBundle(b.releaseID)
}

// stageBundle installs and verifies immutable release content without selecting
// it. Upgrade uses this before stopping the old daemon, so a bad package cannot
// turn a running node into downtime.
func (p releasePaths) stageBundle(b checkedBundle) (string, error) {
	defer publicUmask()()
	releases := filepath.Join(p.root, "releases")
	final := filepath.Join(releases, b.releaseID)
	if err := p.preflightCommandLinks(); err != nil {
		return "", err
	}
	if err := p.check(p.root, releases, final); err != nil {
		return "", err
	}
	if err := os.MkdirAll(releases, 0o755); err != nil {
		return "", err
	}
	for _, dir := range []string{p.root, releases} {
		if err := os.Chmod(dir, 0o755); err != nil {
			return "", err
		}
	}
	if info, err := os.Lstat(final); os.IsNotExist(err) {
		stage, err := os.MkdirTemp(releases, ".stage-")
		if err != nil {
			return "", err
		}
		keep := false
		defer func() {
			if !keep {
				_ = os.RemoveAll(stage)
			}
		}()
		for _, name := range b.files() {
			if err := copyBundleFile(b.root, stage, name); err != nil {
				return "", err
			}
		}
		if err := os.WriteFile(filepath.Join(stage, "MANIFEST.sha256"), b.manifest, 0o644); err != nil {
			return "", err
		}
		if _, err := checkBundle(stage); err != nil {
			return "", fmt.Errorf("verify staged release: %w", err)
		}
		if err := syncTree(stage); err != nil {
			return "", err
		}
		// MkdirTemp deliberately starts private. The immutable release itself is
		// public executable content; daemon and runner accounts must traverse it.
		if err := os.Chmod(stage, 0o755); err != nil {
			return "", err
		}
		if err := os.Rename(stage, final); err != nil {
			return "", err
		}
		if err := syncDir(releases); err != nil {
			return "", err
		}
		keep = true
	} else if err != nil {
		return "", err
	} else {
		if !info.IsDir() {
			return "", fmt.Errorf("installed release path %s is not a directory", final)
		}
		staged, err := checkBundle(final)
		if err != nil {
			return "", fmt.Errorf("installed release %s is damaged: %w", b.releaseID, err)
		}
		if staged.releaseID != b.releaseID {
			return "", fmt.Errorf("installed release %s has a different manifest: %s", b.releaseID, staged.releaseID)
		}
	}

	return final, nil
}

func (p releasePaths) selectBundle(releaseID string) (string, error) {
	defer publicUmask()()
	if err := p.check(p.root, filepath.Join(p.root, "current")); err != nil {
		return "", err
	}
	if err := os.MkdirAll(p.root, 0o755); err != nil {
		return "", err
	}
	if err := os.Chmod(p.root, 0o755); err != nil {
		return "", err
	}
	tmp := filepath.Join(p.root, fmt.Sprintf(".current-%d", os.Getpid()))
	_ = os.Remove(tmp)
	if err := os.Symlink(filepath.Join("releases", releaseID), tmp); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, filepath.Join(p.root, "current")); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	if err := syncDir(p.root); err != nil {
		return "", err
	}
	return filepath.Join(p.root, "current"), nil
}

func (p releasePaths) currentReleaseID() (string, error) {
	current := filepath.Join(p.root, "current")
	target, err := os.Readlink(current)
	if err != nil {
		return "", err
	}
	clean := filepath.Clean(target)
	wantDir := filepath.Join("releases", filepath.Base(clean))
	if filepath.IsAbs(target) || clean != wantDir {
		return "", fmt.Errorf("%s has unsafe target %q", current, target)
	}
	return filepath.Base(clean), nil
}

func copyBundleFile(srcRoot, dstRoot, name string) error {
	src := filepath.Join(srcRoot, filepath.FromSlash(name))
	dst := filepath.Join(dstRoot, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	for dir := filepath.Dir(dst); ; dir = filepath.Dir(dir) {
		if err := os.Chmod(dir, 0o755); err != nil {
			return err
		}
		if dir == filepath.Clean(dstRoot) {
			break
		}
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	mode := os.FileMode(0o644)
	if executableFiles[name] {
		mode = 0o755
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if err := out.Chmod(mode); err != nil {
		out.Close()
		return err
	}
	_, copyErr := io.Copy(out, in)
	if copyErr == nil {
		copyErr = out.Sync()
	}
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func syncTree(root string) error {
	var dirs []string
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			dirs = append(dirs, path)
			return nil
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		err = f.Sync()
		closeErr := f.Close()
		if err != nil {
			return err
		}
		return closeErr
	})
	if err != nil {
		return err
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := syncDir(dirs[i]); err != nil {
			return err
		}
	}
	return nil
}

func (p releasePaths) commandLinks() map[string]string {
	links := make(map[string]string)
	for _, name := range []string{"agent-bus", "agent-busd", "agent-bus-admin", "agent-bus-runner", "agent-bus-setup", "agent-bus-token"} {
		links[name] = filepath.Join(p.root, "current", name)
	}
	for _, name := range []string{"ab-claude", "ab-codex", "ab-opencode", "ab-agy"} {
		links[name] = filepath.Join(p.root, "current", "launchers", name)
	}
	// The Claude plugin starts the MCP face by this name on PATH; the
	// compiled binary takes its part from the name it is run under.
	links["agent-bus-mcp"] = filepath.Join(p.root, "current", "agent-bus-ts")
	return links
}

func (p releasePaths) preflightCommandLinks() error {
	for name := range p.commandLinks() {
		path := filepath.Join(p.bin, name)
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink == 0 {
			return fmt.Errorf("refusing to replace unrelated command %s; move it and run setup again", path)
		}
	}
	return nil
}

func (p releasePaths) installCommandLinks() error {
	defer publicUmask()()
	if err := p.check(p.bin); err != nil {
		return err
	}
	if err := os.MkdirAll(p.bin, 0o755); err != nil {
		return err
	}
	if err := os.Chmod(p.bin, 0o755); err != nil {
		return err
	}
	// The Go dashboard's link, from before 0.8.50, would dangle.
	if old := filepath.Join(p.bin, "agent-bus-web"); isSymlink(old) {
		_ = os.Remove(old)
	}
	for name, target := range p.commandLinks() {
		path := filepath.Join(p.bin, name)
		tmp := filepath.Join(p.bin, fmt.Sprintf(".agent-bus-%s-%d", name, os.Getpid()))
		_ = os.Remove(tmp)
		if err := os.Symlink(target, tmp); err != nil {
			return err
		}
		if err := os.Rename(tmp, path); err != nil {
			_ = os.Remove(tmp)
			return err
		}
	}
	return nil
}

// publicUmask sets umask 022 for setup's writes of public release content,
// whatever the caller's: under sudo with umask 077 the manifest came out 0600
// and the links lrwx------, and macOS applies a symlink's own mode to readlink,
// so another account could not resolve /usr/local/bin/agent-bus-runner (J215).
// The returned func restores the caller's umask.
func publicUmask() func() {
	old := syscall.Umask(0o022)
	return func() { syscall.Umask(old) }
}

func isSymlink(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode()&os.ModeSymlink != 0
}

// files is every artifact the manifest names, sorted: the required ones and
// the web face's tree.
func (b checkedBundle) files() []string {
	out := make([]string, 0, len(b.fileHashes))
	for name := range b.fileHashes {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}
