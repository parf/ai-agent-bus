#!/usr/bin/env bash
# Opens #ab-ceo in its own kitty window and returns; #ab-ceo starts the AB-DVP team through the bus.
# A launch from inside a Claude Code tool shell inherits CLAUDE_CODE_CHILD_SESSION, which turns transcript saving off: drop it.
dir=/usr/local/src/ai-agent-bus
kitty --hold --title CEO --directory "$dir/.ai-team/ceo" \
  env $(env | sed -n 's/^\(AGENT_BUS_[A-Z_]*\)=.*/-u \1/p') -u CLAUDE_CODE_CHILD_SESSION -u CLAUDE_CONFIG_DIR AGENT_BUS_NAME="${CEO_NAME:-#ab-ceo}" AB_TAB_TITLE=CEO \
  ab-claude "$@" --tag ab-dvp --descr 'CEO: owner contact for AB-DVP' \
  --model claude-opus-5-5 \
  --append-system-prompt "$(cat "$dir/Plans/Team.v2/roles/ceo.md")" \
  "Your bus name is ${CEO_NAME:-#ab-ceo}. Start: read /usr/local/src/ai-agent-bus/.ai-team/ceo/handoff.md first; the team is already up (check readers, do not start it again); then report to the owner." \
  >/dev/null 2>&1 </dev/null &
disown
exit 0
