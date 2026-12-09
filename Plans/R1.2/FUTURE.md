# R1.2 future

📌 **TL;DR:** Follow-up not part of an R1.2 task. Each entry names what it would add.

## Logs page instance names

- On a daemon that does not pair a bare name with its realm spelling, the [Logs page](../../src/web/web-face/node.md#logs) would list a bare `#eventlog/x` and `#eventlog/x@realm` as two instances with the same short name. Today the daemon pairs them, so only one is visible (W1B, T-117 review).
