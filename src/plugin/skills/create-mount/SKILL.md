---
name: create-mount
description: Pin and connect a remote bus as a local mount.
---

1. Confirm the local prefix, remote HTTPS address and certificate pin against the remote Owner's trusted copy. Confirm that a dedicated remote user has access to the intended records. Stop if the pin cannot be verified.
2. Check the local `mount/<prefix>` with `record_lookup`. For a new mount, use `mount_create` with that name, kind `service`, the remote `addr` and protocol `agent-bus`. Tell the person if the daemon refuses the operation.
3. Store the verified pin with `mount_configure` as `{"config":{"pin":"sha256:<verified-hex>"}}` alongside the mount's name. For an existing mount, preserve other Configuration fields. Use `mount_token` to put the dedicated remote user's credential in the mount Secret as `MOUNT_TOKEN=<token>`. Keep the token out of Configuration and summaries.
4. Check the expected prefixed Agent or queue with `record_lookup`. Report verified visibility and any missing access. Keep existing grants intact and ask the person before granting further access.
