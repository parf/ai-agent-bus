#!/bin/bash
# The only runtime here is the MCP fixture. trial.sh hides every host listener and reaps the private processes.
set -euo pipefail
cd "$(dirname "$0")"
if [ "${1:-}" != inside ]; then
  if [ -z "${1:-}" ]; then
    mkdir -p ../tmp
    bin=$(mktemp -d "$PWD/../tmp/first.XXXXXX")
    trap 'rm -rf "$bin"' EXIT
    go build -o "$bin/" ./cmd/agent-bus{,d,-runner}
    ln -s "$PWD/.claude-plugin" "$bin/"
    ln -s "$PWD/plugin" "$bin/"
  else
    bin=$1
  fi
  CLIENT_BIN=$bin timeout -s HUP -k 3 30 bash ./launchers/trial.sh bash "$PWD/smoke-first.sh" inside "$bin" >"$bin/first.log" 2>&1 || {
    cat "$bin/first.log" >&2
    echo "FAIL smoke first" >&2
    exit 1
  }
  rm -f "$bin/first.log"
  echo "smoke first passed"
  exit
fi

bin=$2
d=$AB_TEST_DIR
step="CLI status"
trap 'echo "FAIL smoke first: $step" >&2' ERR
agent-bus status | jq -e --arg owner "$AB_TEST_OWNER" '.you == $owner' >/dev/null
step="register and list"
inbox='#inbox@localhost'
agent-bus register "$inbox" --kind agent --allow '*' >/dev/null
token=$(agent-bus token "$inbox")
peer() { AGENT_BUS_NAME=$inbox AGENT_BUS_TOKEN=$token agent-bus "$@"; }
agent-bus ls "$inbox" | grep -F "$inbox" >/dev/null
step="send and receive"
agent-bus send "$inbox" 'one message' >/dev/null
peer consume --wait 3s | jq -e '.body == "one message"' >/dev/null

step="runner script call and answer"
mkdir -p "$d/agent.d/echo" "$d/runner"
printf '%s\n' '#!/bin/sh' 'echo "hello $1"' >"$d/agent.d/echo/echo.sh"
chmod 755 "$d/agent.d/echo/echo.sh"
echo '{"description":"Smoke echo","command":"./echo.sh","form":"args"}' >"$d/agent.d/echo/agent.json"
echo '{"echo":{"sandbox":"off"}}' >"$d/runner/agents.json"
runner='#runner/smoke@localhost'
agent-bus register "$runner" --kind agent --allow '@owner' >/dev/null
rt=$(agent-bus token "$runner")
AGENT_BUS_NAME=$runner AGENT_BUS_TOKEN=$rt "$bin/agent-bus-runner" --agents "$d/agent.d" --host "$d/runner" &
runner_pid=$!
agent-bus call "$runner" --wait 5s status | jq -e '.body | contains("#echo@localhost")' >/dev/null
agent-bus call '#echo@localhost' --wait 5s smoke | jq -e '.body == "hello smoke"' >/dev/null

kill "$runner_pid"
wait "$runner_pid" || :

step="launcher and MCP fixture"
printf '%s\n' '#!/bin/sh' 'exec bun "$FIXTURE" "$@"' >"$d/runtime"
chmod 755 "$d/runtime"
export FIXTURE=$PWD/mcp/launcher-runtime-fixture.ts TEST_RUNTIME=claude TEST_PEER=$inbox TEST_EVENTS=$d/events
export CLAUDE_BIN=$d/runtime CLAUDE_CONFIG_DIR=$HOME/.claude
AGENT_BUS_NAME='#claude/smoke@localhost' agent-bus launcher claude 'smoke' &
launcher=$!
question=$(peer consume --wait 8s)
jq -e '.body == "launcher-question"' <<<"$question" >/dev/null
peer send "$(jq -r .from <<<"$question")" --topic launch --tag test launcher-answer >/dev/null
wait "$launcher"
