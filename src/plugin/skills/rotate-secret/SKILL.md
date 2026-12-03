---
name: rotate-secret
description: Replace a record's Secret and guide the Agent restart that applies it.
---

1. Confirm the exact Agent or instance with `record_lookup` and identify its runner with `runner_status`. Check the package guide for which credentials belong in the bus Secret. A value in the runner's host env can take precedence.
2. Replacing a Secret replaces the whole env block. Have the person assemble the complete replacement from their secure source, keeping every unrelated entry. Use `record_secret` with the record's name and the complete replacement if the person has supplied it for this operation. Otherwise have them enter the full replacement in the Web Face Secret editor. Keep values out of summaries.
3. After the write succeeds, have the person select **Restart** for that Agent or instance on its runner's settings page. Check `runner_status` for the resulting state and report the restart or its refusal without repeating a Secret value.
