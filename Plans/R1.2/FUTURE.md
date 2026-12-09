# R1.2 future

📌 **TL;DR:** Follow-up not part of an R1.2 task. Each entry names what it would add.

## Retire from the faces

- A `record.retire` capability marking `status` `retired`, with its MCP tool and a Danger Zone action on the web face, beside **Deactivate**. Today a record is retired with `agent-bus manage <name> --status=retired` or a status edit ([down and retired](records.md#down-and-retired)).

## Runner open-files limit

- The runner's `status` reports a sandboxed agent's open-files limit, which it sets with `prlimit` and enforces, and the runner page shows it beside memory and processes. Today the status omits it, so [RW12](TODO.md#runner-web-additions) shows only the limits the status reports.

## Logs page instance names

- On a daemon that does not pair a bare name with its realm spelling, the [Logs page](../../src/web/web-face/node.md#logs) would list a bare `#eventlog/x` and `#eventlog/x@realm` as two instances with the same short name. Today the daemon pairs them, so only one is visible (W1B, T-117 review).
