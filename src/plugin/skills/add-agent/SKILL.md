---
name: add-agent
description: Register an Agent and grant access to the named callers.
---

1. Confirm the Agent's full bus name, description and the users or groups that should use it. Ask for any missing details.
2. Look it up with `record_lookup`. If it is new, use `record_register` with its name, kind `agent`, description and the requested Allow list. Keep any returned credential out of the conversation and direct the person to the runner's token handover instructions when needed.
3. If the Agent already exists, verify that it is the intended record. Add the requested rights with `record_save` using a list delta, for example `{"name":"#example@node","add_to_set":{"allow":["caller@node"]}}`. Preserve its other grants and stop on a refusal.
4. Verify the name and Allow with `record_lookup`. Report the record and grants. If the Agent is not yet serving, tell the person to start it on its runner.
