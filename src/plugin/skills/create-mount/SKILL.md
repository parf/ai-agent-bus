---
name: create-mount
description: Pin and connect a remote bus as a local mount.
---

1. Confirm the local prefix, remote HTTPS address and certificate pin against the remote Owner's trusted copy. Confirm that a dedicated remote user has access to the intended records. Stop if the pin cannot be verified.
2. Check the local `mount/<prefix>` with `record_lookup`. For a new mount, use `mount_create` with that name, kind `service`, the remote `addr` and protocol `agent-bus`. Tell the person if the daemon refuses the operation.
3. Read the mount's Configuration with `record_config` using its name. Stop if the read is refused. Merge the verified pin into the returned object, starting with an empty object if the read returns null. Pass the name and the whole merged `config` to `mount_configure` so existing aliases, limits and other entries are preserved. Use `mount_token` to put the dedicated remote user's credential in the mount Secret as `MOUNT_TOKEN=<token>`. Keep the token out of Configuration and summaries.
4. Check the expected prefixed Agent or queue with `record_lookup`. Report verified visibility and any missing access. Keep existing grants intact and ask the person before granting further access.
