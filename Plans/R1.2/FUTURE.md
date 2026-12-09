# R1.2 future

📌 **TL;DR:** Follow-up not part of an R1.2 task. Each entry names what it would add.

## Logs page instance names

- On a daemon that does not pair a bare name with its realm spelling, the [Logs page](../../src/web/web-face/node.md#logs) would list a bare `#eventlog/x` and `#eventlog/x@realm` as two instances with the same short name. Today the daemon pairs them, so only one is visible (W1B, T-117 review).

## Client identity lookup

- The identity check's `/lookup` would share each client's deadline and answer shape. Rust's lookup takes the client's per-request default rather than the connect budget its `/status` uses (W2B). TypeScript raises an unparsable 200 as `UnexpectedAnswer` where the others call it a mismatch (W1B). Both are reviews of SN1's client change.
