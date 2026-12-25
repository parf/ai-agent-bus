#!/bin/bash
# Export only runtime files, preserving the relative imports used by native agents.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
dest=${1:?usage: agents/package.sh <runtime-root>}
mkdir -p "$dest/agents"
dest=$(realpath "$dest")
"$here/slack/package.sh" "$dest/agents/slack"
"$here/telegram/package.sh" "$dest/agents/telegram"
"$here/nc-talk/package.sh" "$dest/agents/nc-talk"
"$here/ai/package.sh" "$dest/agents/ai"
"$here/voyage/package.sh" "$dest/agents/voyage"
"$here/bedrock/package.sh" "$dest/agents/bedrock"
"$here/linear/package.sh" "$dest/agents/linear"
"$here/tts/package.sh" "$dest/agents/tts"
"$here/say/package.sh" "$dest/agents/say"
"$here/transcribe/package.sh" "$dest/agents/transcribe"
"$here/qdrant/package.sh" "$dest/agents/qdrant"
"$here/rag/package.sh" "$dest/agents/rag"
"$here/smtp/package.sh" "$dest/agents/smtp"
"$here/imap/package.sh" "$dest/agents/imap"
"$here/eventlog/package.sh" "$dest/agents/eventlog"
"$here/dbsync/package.sh" "$dest/agents/dbsync"
"$here/filescan/package.sh" "$dest/agents/filescan"
"$here/webhook/package.sh" "$dest/agents/webhook"
"$here/fetch/package.sh" "$dest/agents/fetch"
"$here/sms-telnyx/package.sh" "$dest/agents/sms-telnyx"
"$here/db/package.sh" "$dest/agents/db"
if [ -x "$here/debug/package.sh" ]; then
  "$here/debug/package.sh" "$dest/agents/debug"
else
  for file in agent.json env.dist debug.py; do
    mode=0644
    [ "$file" != debug.py ] || mode=0755
    install -D -m "$mode" "$here/debug/$file" "$dest/agents/debug/$file"
  done
fi
files=(
  package-tree.sh
  shared/metadata.py shared/envfile.py shared/provider_http.py shared/file_caller.py shared/bigfile_input.py shared/mail.py shared/mail_oauth.py shared/change_sync.py shared/subscriptions.py shared/subscription_filters.py shared/event_rings.py shared/batch_job.py shared/batch_runner.py shared/sigv4.py
  standalone/tmux-sessions/config.json.dist standalone/tmux-sessions/agent.json standalone/tmux-sessions/agent.webp standalone/tmux-sessions/sessions.py standalone/tmux-sessions/install.py standalone/tmux-sessions/package.sh
  standalone/install.py
  standalone/systemd/agent.json standalone/systemd/agent.webp standalone/systemd/env.dist standalone/systemd/systemd.py standalone/systemd/install.py
  standalone/server-info/agent.json standalone/server-info/agent.webp standalone/server-info/env.dist standalone/server-info/server-info.py standalone/server-info/install.sh
  standalone/git/agent.json standalone/git/agent.webp standalone/git/env.dist standalone/git/git_agent.py standalone/git/install.py standalone/git/autopull.py
  standalone/logwatch/agent.json standalone/logwatch/agent.webp standalone/logwatch/env.dist standalone/logwatch/logwatch.py standalone/logwatch/install.py standalone/logwatch/cleaning.py standalone/logwatch/filters.py standalone/logwatch/watcher.py
)
for file in "${files[@]}"; do
  mode=0644
  [ ! -x "$here/$file" ] || mode=0755
  install -D -m "$mode" "$here/$file" "$dest/agents/$file"
done
mkdir -p "$dest/clients/python/agent_bus" "$dest/internal/version"
install -m 0644 "$here"/../clients/python/agent_bus/*.py "$dest/clients/python/agent_bus/"
install -m 0644 "$here/../clients/LICENSE.md" "$dest/clients/LICENSE.md"
install -m 0644 "$here/../internal/version/VERSION" "$dest/internal/version/VERSION"
install -m 0644 "$here/VERSION" "$dest/agents/VERSION"
install -m 0644 "$here/protocol.json" "$dest/agents/protocol.json"

install -m 0644 "$here/../../LICENSE.md" "$dest/agents/LICENSE.md"
install -d -m 0755 "$dest/agents/licenses"
install -m 0644 "$here/../../licenses/NOTICE.md" "$dest/agents/licenses/NOTICE.md"
