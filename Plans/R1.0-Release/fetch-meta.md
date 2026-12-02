# Fetch response metadata

📌 **TL;DR:** RD192 adds conditional reads and standardizes the structured
Fetch answers. The built contract lives in the
[Fetch guide](../../docs/agents/fetch.md#get-with-metadata).

## Decision and scope

- Metadata is opt-in on JSON `get`. Metadata and `curl` answers are one
  JSON object with the untrusted-content warning inside it. Plain
  `get` keeps its warning prefix.
- The implementation uses the existing bounded redirect and destination
  checks. Validators apply to the first hop. Local refusals, including
  response framing and length limits, still apply.

## Acceptance and mutants

| Fixture check | Change that must fail it |
|---|---|
| Validators require metadata and are absent after a redirect | Accept a validator without metadata or forward it to a later hop |
| Both legacy HTTP-date inputs reach the first hop in IMF-fixdate | Forward the original date text |
| The destination of a redirected metadata read is checked before dialing | Skip its address check |
| A 304 and other final non-2xx statuses have null text | Attach text to a 304 or extract another error body |
| Metadata and curl parse as one object from byte zero | Restore either warning prefix |
