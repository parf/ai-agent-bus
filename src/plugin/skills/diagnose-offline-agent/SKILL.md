---
name: diagnose-offline-agent
description: Diagnose an Agent's availability using record status, runner status and retained events.
---

1. Confirm the Agent's full name and node. Use `node_status` and `record_lookup` to see whether the bus answers, whether the record is visible and whether it has a reader. A refusal or an unseen record alone cannot establish that the Agent is offline.
2. Read `runner_status` for the runner expected to serve it. Check the specific Agent or instance for a disabled entry, a missing prerequisite, a refusal or a recent exit. If the runner is unknown, ask the person where it should be running.
3. Ask the person to open the record's **Events** card in the Web Face and share relevant, redacted warnings. Distinguish a refused or unavailable log from an empty one.
4. State the likely cause and the evidence for it. Name the smallest next action, such as supplying a missing setting, enabling the Agent or restarting it through the runner's settings page. Ask the person to perform any change and check status again.
