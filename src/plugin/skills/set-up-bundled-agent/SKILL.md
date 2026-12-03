---
name: set-up-bundled-agent
description: Guide installation, registration and enablement of a bundled Agent.
---

1. Confirm the bundle, target runner and intended Agent or instance name. Use `runner_status` to check that runner and follow the chosen package's guide for Configuration, Secret and access.
2. If the bundle is already available on the runner, use that copy. If it needs installing, give the person the runner call to run, for example `agent-bus call '#runner/example@node' --wait=60s --body='install package-name'`. Replace the placeholders with the confirmed runner and package.
3. Let a managing runner register its Agent. For a self-serving package that needs a new record, use `record_register` and have the person hand the token to that runner as described in the package guide. For an existing record, check the owner and name with `record_lookup` before changing it. Apply the package's requested Configuration with `record_configure` and have the person set any required Secret through the record's Secret editor.
4. Have the person select **Enable** on the runner's settings page for the Agent or instance if needed. Check `runner_status` and `record_lookup` afterwards. Report what is registered and enabled and name any remaining prerequisite.
