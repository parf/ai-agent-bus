#!/usr/bin/env bash
# The team's starter: hands over to the shared engine (~/src/ai-team). Config: roster, team.conf beside this file.
team_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
engine=${AI_TEAM_HOME:-$HOME/src/ai-team}/bin/ai-team
[[ -x $engine ]] || { echo "start-agents: ai-team engine missing: $engine (set AI_TEAM_HOME)" >&2; exit 69; }
exec "$engine" --team "$team_dir" "$@"
