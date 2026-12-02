# Fetch response metadata

📌 **TL;DR:** Fetch can report the result of a conditional read and return
enough metadata to make the next one. The metadata form of get and all
successful curl answers start with a JSON object that carries the
untrusted-content warning in a field.

## Get with metadata

`meta: true` is available in the JSON form of `get`.

```json
{"method":"get","url":"https://example.org/","format":"markdown","meta":true,"if_none_match":"\"v2\"","if_modified_since":"Sun, 06 Nov 1994 08:49:37 GMT"}
```

- `format` defaults to `text` and accepts `markdown`. The two validators
  require `meta: true`. Their values must be bounded visible ASCII, and
  `if_modified_since` must parse as an HTTP-date.
- The answer is exactly one JSON object from its first byte. The warning
  goes inside the object in the `warning` string. Plain `get <url>` keeps
  its warning prefix and readable text.

| Field | Value |
|---|---|
| `warning` | Untrusted-content warning |
| `status` | Final HTTP status |
| `url` | Final URL after redirects |
| `fetched_at` | UTC RFC 3339 timestamp |
| `content_type`, `etag`, `last_modified` | Headers from the final response, or null when absent |
| `text` | Extracted text or Markdown for a 2xx response, null for every other final status |

- A 304 can carry an ETag or Last-Modified from its own response. Its
  `text` is null, just as for a final 404 or 410.
- The existing redirect loop follows at most five redirects and refuses
  HTTPS-to-HTTP. The first request carries any validators. Every redirect
  drops them, including same-origin redirects. Each destination goes
  through the same allowlist, address and pinned DNS checks.
- Local refusals still return a local error. Response header and framing
  bounds apply. Content extraction and its binary, compression and charset
  checks apply to a successful 2xx body.

## Curl response

A successful curl answer is a single JSON object from byte zero with
`warning`, `status`, `headers`, `body` and `body_encoding`. The raw
body encoding, repeated headers and local error forms retain their
existing meanings. Consumers parse the whole response directly.

## Acceptance

- In fixtures, verify both validators on the first request and neither
  after redirect. Verify a redirected metadata read goes through the
  existing address policy before any destination connection.
- Check that 304 and other non-2xx answers contain null text, and that a
  2xx page uses the requested extraction format. Both structured answers
  must parse from byte zero and include their warning inside the object.
- Refuse either validator without metadata. Prove each of those
  boundaries with a focused assertion that fails when its behavior is
  removed.
- Update the [Fetch guide](../../docs/agents/fetch.md#what-it-does) and
  the agent's exported help together with the implementation.
