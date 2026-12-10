# SMTP: send mail from your account

📌 **TL;DR:**
- **Problem:** reports and alerts should arrive by mail, but handing your mail password to every script or AI session is risky.
- **Outcome:** people, scripts and AI assistants send an email from one of your mail accounts without seeing its password; each call sends one message once, and you decide who may send, and to whom.
- **Start:** ask what the helper can do: `agent-bus help '#smtp/work@node.example'` ([Try this first](#try-this-first)).

## What it does

- ✅ **Send one message:** a subject, plain text, optional HTML, to up to 20 recipients across to, cc and bcc (`send`).
- ✅ **Reply in a thread:** add headers such as In-Reply-To, References, Reply-To or Auto-Submitted; the answer names the Message-ID the mail carries ([headers](#headers)).
- ✅ **From is the configured account** unless Configuration lets callers set it.
- ⚠️ **Each call submits once and never retries;** HTML is never rendered and nothing is fetched.
- 🚫 **Not for:** reading mail (use [IMAP](imap.md#what-it-does)), attachments (not supported), or bulk mailing lists.

## You'll need

- The [host runner](../runner/setup.md#the-host-runner), Python 3 and network access.
- A mail account that allows SMTP sign-in; for Gmail an [app password](https://support.google.com/accounts/answer/185833) (needs 2-Step Verification), since the normal password does not work.

## Try this first

Use the complete name of your [enabled instance](#installing-it) in the commands below.

- Ask the helper what it can do (help needs no credentials; the examples below send real mail):

```sh
agent-bus help '#smtp/work@node.example'
```

## Use examples

- **Mail the team a build report:** send `{"method":"send","to":["team@example.com"],"subject":"Build report","text":"Build passed."}`.
- **Send HTML with an archive copy:** add `"bcc":["archive@example.com"]` and an `html` string to the same JSON.
- **Answer in the requester's thread:** add `"headers":{"In-Reply-To":"<req@example.org>","References":"<req@example.org>","Auto-Submitted":"auto-replied"}`; keep the answer's `message_id` to match their reply.
- **Each send is real mail:** do it only when you mean to.

## Installing it

Use the SMTP package included with the bus installation. Add one instance per mail account.

### Connect a Gmail account

- Gmail works with an **app password** (needs 2-Step Verification); your normal Google password is refused.
- One app password can serve both [`#imap`](imap.md#connect-a-gmail-account) and `#smtp`.
- Example: `your.name@gmail.com`, runner of `ann`.

1. Create the app password at <https://myaccount.google.com/apppasswords>.
2. Put the account in its private file `/var/lib/agent-bus/runner/smtp/gmail/env` (owned by `agent-bus-runner`, mode 0600), quoting the password:

   ```sh
   SMTP_USERNAME='your.name@gmail.com'
   SMTP_PASSWORD='abcdefghijklmnop'
   ```

3. Add `"smtp/gmail": {"enabled": true, "sandbox": "on"}` to the [runner inventory](../runner/configuration.md#inventory) and reload the runner; it creates `#smtp/gmail@node.example`. Then set the sender (server defaults are already Gmail's, smtp.gmail.com:587 with STARTTLS):

   ```sh
   echo '{"sender":"your.name@gmail.com"}' | agent-bus config '#smtp/gmail@node.example' -
   ```

4. Check with a mail to yourself at another address: `agent-bus call '#smtp/gmail@node.example' '{"method":"send","to":["ann@example.com"],"subject":"Test","text":"Hello"}'`.
   - Gmail files mail you send to your own Gmail address under Sent, not the inbox.

For another SMTP provider, set the [Configuration](#configuration) and [private credentials](#secret-keys), enable the instance in the runner inventory, then reload. Preserve other inventory entries.

## Configuration

- **What:** the sender address and mail server, plus an optional recipient allowlist.
- **Every recipient is checked before connecting;** a TLS failure never falls back to plain.

<details>
<summary>Keys</summary>

| Key | Meaning |
|---|---|
| `sender` | Required bare ASCII sender address |
| `host`, `port` | Defaults smtp.gmail.com and 587 |
| `mode` | starttls (default), tls (implicit TLS, usually port 465), or plain |
| `auth` | password (AUTH PLAIN, default) or xoauth2 (Google OAuth refresh) |
| `recipients` | Optional array of exact addresses or domains; omitted or empty admits any recipient |
| `cafile` | Optional public CA trust file readable inside the sandbox; omitted uses system trust |
| `allow_plaintext` | Default false; true permits plain mode only to a loopback address and allows port 25 |
| `allow_from` | Default false; true lets callers set the From and Sender headers. The envelope sender stays `sender` |

</details>

## Secret keys

- **The account's sign-in lives only** in this instance's private host file `<host>/smtp/<instance>/env` (mode 0600, owned by the runner account; see [where settings belong](../runner/configuration.md#where-settings-belong)).
- **Never** in Configuration, a call or bus Secret; credentials are never logged.

<details>
<summary>Keys</summary>

| Key | When |
|---|---|
| `SMTP_USERNAME` | Always; for Gmail, the authenticated account |
| `SMTP_PASSWORD` | `auth=password` |
| `SMTP_CLIENT_ID`, `SMTP_CLIENT_SECRET`, `SMTP_REFRESH_TOKEN` | `auth=xoauth2` |

- Keep package-wide `smtp/env` free of account credentials when instances use different accounts; `env.dist` declares names only; protocol traces are never logged.
- Get the refresh token yourself through Google's consent flow with offline access and scope `https://mail.google.com/` ([XOAUTH2](https://developers.google.com/workspace/gmail/imap/xoauth2-protocol), [offline access](https://developers.google.com/identity/protocols/oauth2/web-server#offline)); the agent has no browser.
- Each call refreshes once at the fixed `https://oauth2.googleapis.com/token`, no redirect or retry; the access token stays in that process's memory.
- An XOAUTH2 refusal returns a fixed text, never Google's echoed challenge.

</details>

## Who may use it

- **Only the owner at first** (`@owner`).
- **A grant means "send as this mailbox",** with no volume limit beyond the provider's quotas.
- **Set `recipients` before granting it broadly.**
- **A caller's headers that route replies (Reply-To, Disposition-Notification-To, Return-Receipt-To, Errors-To) send answers wherever the caller likes,** and with `allow_from` its From names anyone; grant such an instance only to callers you would let write as this mailbox.

## Troubleshooting

| Answer | Meaning and what to do |
|---|---|
| accepted | Server accepted the message (queue id if given), with the `message_id` it carries; not a promise of inbox delivery. |
| partial | Accepted for the named recipients; refused ones carry codes. Do not resend to everyone. |
| refused | Definite SMTP refusal (auth, MAIL FROM or final DATA 4xx/5xx); code and reason, credentials masked. |
| not_sent | Bad request, missing credentials or a failure before sending; nothing was sent. |
| unknown | Connection lost while sending; the mail may have gone out. Check for its `message_id` before retrying (the answer says so too). |
| `invalid_grant` | Renew the account's consent and refresh token. |

## Warnings and alerts

Besides the [entries every runner agent gets](README.md#warnings-and-alerts), `#smtp` reports these.

| Level | When | What to do |
|---|---|---|
| alert | The server refuses the sign-in, or the OAuth refresh is rejected (`invalid_grant`) | Check the host file; renew the consent and refresh token |
| alert | The server cannot be reached, or TLS or STARTTLS fails | Check `host`, `port`, `mode` and `cafile` |
| alert | `sender` or a required sign-in key is missing or invalid | Fix Configuration or the host file |
| warning | A send's outcome is `unknown`: the connection was lost while sending | Check before anyone retries |
| warning | Some recipients were refused (`partial`), or the server refused a send for a reason other than sign-in | Read the codes; check the recipients and the quota |

## Headers

- **What:** `headers` is an object of header names and values, added to the mail exactly as given, after the agent's own headers.
- **Taken:** at most 20, each one line of printable ASCII (tabs allowed) of at most 998 bytes with its name; a name is a token such as `In-Reply-To`, given once in any case.
- **Never:** Date and Message-ID are always the agent's; To, Cc, Bcc and Subject are fields; Return-Path, Received, DKIM-*, ARC-*, Authentication-Results, MIME-Version and Content-* belong to the servers and the body; Resent-* describe a resend, which this agent never does. From and Sender need `allow_from`.
- **Refused:** a CR, LF or NUL, a longer line (no folding), a non-ASCII value, a name not a token, a repeated name or a 21st header; the error names the header and nothing is sent.

## Technical details

<details>
<summary>Message rules and limits</summary>

- Fields: subject, text, optional html, to, cc, bcc and [headers](#headers); duplicate recipients submit once; Bcc stays in the SMTP envelope only.
- Addresses: one bare ASCII address each, no display name or quoted local part; local parts use letters, digits, `.`, `_`, `+`, `'` or `-`; punycode domains.
- The sender supplies MAIL FROM, and From unless `allow_from`; EHLO uses its domain; Date is set at build; MIME keeps outgoing bytes 7-bit, including Russian text.
- Auth: AUTH PLAIN (app passwords) or Google OAuth2 XOAUTH2.
- Message-ID is stable per delivered bus message id, on the sender's domain; servers need not deduplicate by it.
- Mail up to 1 MiB, subject 998 UTF-8 bytes, reply line 4 KiB, whole reply 64 KiB; the whole operation, including DNS, TLS and auth, is bounded by the delivered deadline and 60 seconds.

</details>

<details>
<summary>TLS and allowlist matching</summary>

- TLS 1.2 or later with certificate and hostname checks; STARTTLS must be advertised and succeed, then EHLO again before auth ([Gmail SMTP](https://developers.google.com/workspace/gmail/imap/imap-smtp)).
- A domain entry matches that whole domain, case-insensitively, no subdomains.
- An address entry keeps local-part case: `Bob@Example.com` matches `Bob@example.com`, not `bob@example.com` or `Bob@example.com.evil.test`.

</details>
