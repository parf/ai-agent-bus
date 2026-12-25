# Telegram: talk to your AI from your phone

📌 **TL;DR:**
- **Problem:** your AI is working on your computer, gets stuck on a question ("deploy now?"), and waits until you are back at your desk.
- **Outcome:** it sends you the question on Telegram; you tap **Reply** and your answer goes back to the same AI conversation.
- **Start:** ask it what it can do: `agent-bus help '#telegram/ann@node.example'` ([Try this first](#try-this-first)).

## What it does

- ✅ **Messages to your phone:** the AI posts an update or asks a question.
- ✅ **Answers back to the right conversation:** replying to its message, or starting yours with its tag such as `#b`, reaches that session.
- ✅ **Choices as buttons:** the AI asks with buttons under its message; your tap goes back to that session ([buttons](#buttons)).
- ✅ **Read a chat:** the recent messages the bot has seen there.
- ✅ **Forward alerts:** matching group messages go to an AI session.
- ✅ **Quiet a noisy chat:** tell the bot to ignore a chat and nothing from it reaches the AI.
- ✅ **Control:** only people you list may pick sessions; an open group can be limited to one session.
- 🚫 **Not for:** teams that live in Slack (use [Slack](slack.md)), a plain text message to someone without Telegram (use [SMS](sms.md)), or content that must not pass through Telegram's servers.

- Other methods edit, react to or delete messages; `refused` and `channels` identify blocked senders and known chats, and `whoami` names the bot.

- Slack uses the same [reply routing](#reply-routing).
- How its subscriptions differ from the shared rules is in [what each helper does today](subscriptions.md#what-each-helper-does-today), the same as Slack.

## You'll need

- The [host runner](README.md#runner-helpers) and permission to manage it.
- A Telegram bot made with BotFather, and its token (the bot's password).
- An AI session on the bus that may receive your replies.

## Try this first

Use the complete name of your [enabled instance](#installing-it) in the commands below.

- Ask it what it can do (read-only):

```sh
agent-bus help '#telegram/ann@node.example'
```

## Use examples

| I want to… | Command |
|---|---|
| Get a message on my phone | `agent-bus call '#telegram/ann@node.example' 'post Deploy finished; checks passed.'` |
| Answer my AI | In Telegram, **Reply** to its message, or send `#b <your answer>` |
| Ask with buttons (JSON only) | `… '{"method":"post","text":"Save this as?","buttons":[[{"text":"Note","data":"note"},{"text":"Task","data":"task"}]]}'` |
| See the last five messages in a group | `agent-bus call '#telegram/ann@node.example' 'read #dev 5'` |
| Answer your messages in an always-up read-only session | Route to a [read-only offline session](../user/ai-cli.md#read-only-offline-session) |
| Forward group errors to a session | `agent-bus call '#telegram/ann@node.example' 'sub add #dev #claude/main@node.example /error/i'` |
| List or remove forwards | `… 'sub list'`, `… 'sub delete <id>'` |

<details>
<summary>Read formats and subscriptions</summary>

- `read` also accepts JSON: `{"method":"read","channel":"#dev","limit":5}`.
- Filter subscriptions by message text. The text command names and refuses an initial `from=`, `mentions=` or `thread-reply=` selector. A filter that starts with `kinds=` is refused. A filter such as `x=y` still matches message text.
- Subscription management, author checks and refused-copy behavior follow the [shared subscription rules](subscriptions.md#the-shared-behaviour).
- To silence a chat, set its `chats` entry to `{"handler":"drop"}` ([per-chat routing](#per-chat-routing)).

</details>

## Installing it

- An administrator does this once: create a bot in Telegram, store its token on the bus, install the helper on the runner, then list the people allowed to use it.

### Create the bot

<details>
<summary>Step by step in Telegram</summary>

1. Open the verified **@BotFather**, send `/newbot` and answer its questions. You receive the bot token.
2. Open the bot's direct chat and press **Start**, so it may message you.
3. For a group: add the bot, then check [what it sees there](#in-a-group).
4. For a channel: make the bot a channel administrator allowed to post. A linked discussion group is a separate group with its own settings.

</details>

### Connect it to the bus

<details>
<summary>Step by step on the server (runner account <code>agent-bus-runner</code>)</summary>

Paths follow [runner helpers](README.md#runner-helpers).

1. Register it and store the token in **Secret** without echoing it:

   ```sh
   agent-bus register '#telegram/ann@node.example' --kind agent --allow '@owner'
   read -rsp 'Telegram bot token: ' BOT_TOKEN; printf '\n'
   printf 'TELEGRAM_BOT_TOKEN=%s\n' "$BOT_TOKEN" | agent-bus secret '#telegram/ann@node.example' -
   unset BOT_TOKEN
   ```

2. Use the Telegram package included with the bus installation. Add an [inventory](../runner/configuration.md#inventory) entry to `/var/lib/agent-bus/runner/agents.json`, keeping other entries:

   ```json
   {"telegram": {"name": "#telegram/ann@node.example", "enabled": true}}
   ```

3. Give the runner this agent's own bus credential (not the bot token):

   ```sh
   agent-bus token '#telegram/ann@node.example' |
     sudo -u agent-bus-runner sh -c 'umask 077; cat > /var/lib/agent-bus/runner/tokens/%23telegram%2Fann@node.example'
   ```

4. Reload and check; `whoami` names your bot. “not configured” means the Secret is missing: fix it and reload.

   ```sh
   agent-bus call '#runner@node.example' reload
   agent-bus call '#telegram/ann@node.example' whoami
   ```

5. Message the bot. It answers “we do not know you”. As owner, `refused` and `channels` show the user and chat ids it has seen; put them in Configuration.

</details>

## Configuration

- Configuration says who you are on Telegram, which chats have names, and which AI session gets incoming messages.
- Changes apply on the next message.

<details>
<summary>Keys and a full example</summary>

Chat and user ids are decimal **strings**; a group or channel id is often negative. Remove the comments before saving in the web panel's **Configuration**:

```jsonc
{
  "default": "@ann", // outgoing chat for a post without destination
  "aliases": { "@ann": "123456789", "#dev": "-1001234567890" }, // names for chats
  "users": { "123456789": "ann" }, // who may route: Telegram user id → bus person
  "tags": { "b": "#claude/main@node.example" }, // short tag → session
  "route": "#claude/main@node.example", // incoming default session (not `default`)
  "chats": { // see per-chat routing below
    "#dev": {
      "route": "#claude/dev@node.example", // this chat's session
      "tags": false, // incoming #words stay ordinary text
      "anyone": true // unlisted members limited to this chat's session
    }
  }
}
```

```sh
agent-bus config '#telegram/ann@node.example' '{"default":"@ann","aliases":{"@ann":"123456789"},"users":{"123456789":"ann"},"route":"#claude/main@node.example"}'
```

- Each session must exist and allow this agent.

</details>

### In a group

- A bot starts in **privacy mode**: in a group it gets Replies to its posts and commands meant for it. A plain message, even one that mentions the bot, is not one of those: use **Reply**.
- To let it see ordinary conversation, make it a group admin, or turn privacy mode off in @BotFather (`/setprivacy`) and **add the bot to the group again**; the change takes effect only then.
- Check a group: `agent-bus call '#telegram/ann@node.example' 'channel #dev'` says what the bot is there and what reaches it; `whoami` says whether privacy mode is on.
- People who are not in `users` are refused. `"anyone": true` with a `route` on the chat lets them reach that one session ([per-chat routing](#per-chat-routing)).
- An **anonymous admin** posts as the group itself, so the bot cannot tell who it is and refuses. Turn off “Remain anonymous” for that admin, or allow the chat with `anyone`.

<details>
<summary>Technical details: other bots and refused replies</summary>

- In a JSON answer, `whoami` gives the mode as `privacy_mode` (`on` or `off`); `channel` gives the bot's status in a group as `bot_status` and what reaches it as `reaches_bot`.
- In privacy mode the bot also gets commands meant for it, such as `/start@your_bot` ([Telegram privacy mode](https://core.telegram.org/bots/features#privacy-mode)).
- Messages from other bots need Bot-to-Bot Communication Mode, set in @BotFather ([Telegram's rules](https://core.telegram.org/bots/features#bot-to-bot-communication)).
- A refused Reply to a session's post sends that session a notice: the chat, the message, the sender's id and name, and the reason, never the text. It comes at most once an hour per chat and session; the next one says how many were left out.
- The sender chose that name, so it is untrusted: it is cut to 40 characters on one line, without formatting.

</details>

### Reply routing

- Telegram, Slack and [Nextcloud Talk](nc-talk.md#reply-routing) share this router.
- A message goes to the session you replied to, else the one whose tag you used, else the chat's or global default.

<details>
<summary>Technical details: routing order, tags and limits</summary>

An incoming message goes to the first match:

1. **Reply** to a session's post: back to that session.
2. A leading **tag** such as `#b`: that session.
3. Matching **subscriptions**.
4. The chat's **route**, then the global `route`.

- No match: the bot says “not understood” and lists known tags.
- Only the expected session's answer returns, as a reply in the same place.
- A tag stays assigned while its session has a reply link; the session's last link expiring or being evicted frees it. A pinned tag stays, and moving it to another session is refused.
- Reply links last seven days and survive restarts. All of them are one stored value kept under 256 KiB, half the [key-value limit](../03-records-kv.md#rules): past that, the links that expire first are evicted, with a warning in the log. An expired or evicted link is remembered for seven more days; a reply after that, 14 days after the post, is routed as a new message.
- A reply to an expired or evicted link gets “route expired or evicted; use #tag” in the chat; a session's answer to one gets `error: route expired or evicted` and is not posted. After an eviction too large to remember each link, a reply to any message as old as the last forgotten one in that chat gets the same answer, never a route.
- “We do not know you” notices are forgotten before any link.
- The listed person's name is shown; their bus permissions are never given to the bot or the receiving session.
- Answers split into at most eight messages of 4096 UTF-16 units; longer ones end with “… (truncated)”. A posting failure is reported to the session.
- A stored malformed route is logged and skipped; a delivered message stays successful if saving its reply route fails.
- Handling failures are tried three times, then logged and skipped. A message the bus may have delivered, when its answer was lost, is not sent again: the log says “delivery uncertain; not sent again”.
- The “we do not know you” notice is sent at most once per hour.

</details>

### Buttons

- A session's `post` can carry rows of buttons. A tap reaches that session like a **Reply** to the post, as one line: `[<who> (TG button)] <data>`.
- The first tap the session receives is the post's one choice: the buttons become a single “✓ <label> · <who tapped>”, and every later tap gets “already chosen: <label>”.
- The same people may tap as may Reply: listed `users`, or anyone in an `anyone: true` chat on a session post there.

<details>
<summary>Technical details: limits, refusals and repeats</summary>

- `buttons` is JSON only: each button has a `text` of 1–64 characters on one line and a `data` of 1–64 bytes, distinct within the post; at most 8 buttons per row and 16 per post. A bad value is refused by name and nothing is sent.
- A tap is routed only through its post's reply link: no tag, default route or subscription applies, and it is not kept in `read` history.
- Every poll asks Telegram for messages, channel posts and taps by name, so a filter that another program saved for the bot cannot hide taps.
- Each post's buttons and choice are stored with its reply link, so they survive restarts and expire or are evicted with it. A tap after that gets “route expired or evicted; use #tag”.
- Every tap is answered, so Telegram's progress bar stops. A refusal shows only to the person who tapped, never in the chat; “we do not know you” is recorded in `refused` as for a message.
- A tap whose data matches none of the post's buttons gets “unknown button” and goes nowhere. The data is still the tapper's input: the session treats it as untrusted text.
- A tap the bus refuses, or never receives, gets “not delivered; press again”, and no choice is recorded.
- A tap the bus may have received, when its answer was lost, is the post's choice: the buttons close and the tapper gets “delivery uncertain; not sent again”, so no later tap can send the choice twice. The session's answer to it may not reach the chat.
- Telegram resending the same tap gets no second send. If the bot stops after sending a tap and before saving its choice, the tap can reach the session twice: an [uncertain outcome](../04-messaging.md#timeouts-and-uncertain-outcomes).
- If the buttons cannot be replaced by the choice, for example because the post was deleted, that is logged and the choice still holds.
- The tapper's name in the choice is cut to one line and shortened, and the whole label to 64 characters.
- An answer to a routed message is text only; to ask with buttons, a session posts with `buttons` and `reply_to`.

</details>

### Per-chat routing

- Each chat can have its own AI session, can be opened to everyone for that session only, or can be ignored entirely.

<details>
<summary>Technical details: chat settings and channels</summary>

A `chats` entry, keyed by alias or chat id, overrides the global route for that chat.

| Setting | Effect |
|---|---|
| `route` | This chat's session |
| `tags: false` | Incoming tag words stay text; Replies still work |
| `anyone: true` | Unlisted people may use only this chat's route, or Reply to or tap the buttons of a session post in this chat; never other sessions or the global route. Without a local route they get “not understood” |
| `handler: "drop"` | Discard all incoming messages and button taps: no routing, replies, refusal records or seen history; `post` still works. The only handler; cannot combine with `route`, `anyone` or `tags` |

- Channels: an administrator's posts stay confined to that channel's route and its existing reply links, even when Telegram names no sender.
- A session may post via the channel alias; its own posts are not sent back to the bus.
- Readers reply in the linked discussion group, configured separately.

</details>

## Secret keys

- The bot token lives in the bus **Secret**, never in Configuration.

| Key | Meaning |
|---|---|
| `TELEGRAM_BOT_TOKEN` | Required: the bot's password |
| `TELEGRAM_API_URL` | Optional test-server address; omit in real use |

## Who may use it

- The bus allow list decides who may call the helper: `agent-bus manage '#telegram/ann@node.example' --add-allow 'bob@node.example'`.
- The `users` list decides who may talk to AI sessions from Telegram.
- Only the owner and maintainers may use `refused`. Each author manages their own subscriptions; direct Owners and Maintainers manage all, and destination management alone grants no subscription rights.

## Warnings and alerts

`#telegram` [serves itself](README.md#agents-that-serve-themselves), so its web page shows only its starts, stops and exits. **Where** says where to find each of these.

| Where | When | What to do |
|---|---|---|
| page | `TELEGRAM_BOT_TOKEN` is missing | Store the token in Secret, then reload the runner |
| journal | Telegram rejects the token: nothing arrives here; `whoami` says it too | Store a valid token in Secret |
| journal | Another program receives for this bot (`409`): nothing arrives here; `whoami` says it too | Stop the other receiver or webhook |
| page | Configuration is malformed at start, so it does not run | Fix the key the journal names, then reload the runner |
| journal | A receive poll failed; the next one runs 5 s later | Nothing; if it repeats, check the network |
| journal | Telegram has not said who the bot is (`getMe` failing): it serves on, lets the bot's own posts through, and asks again, waiting at most 30 s between asks; a second line says when it is known | Nothing if the second line follows; otherwise check the token and the network |
| journal | A routed message was refused, or failed after three tries | Check that the session exists and allows this agent |
| journal | A button tap went nowhere: its link expired, it matched no button of the post, or the session did not take it | For the last, check that the session exists and allows this agent |
| journal | A subscription copy was dropped (author refused, target gone) | Restore access or fix the target; the next match stays active |

## Troubleshooting

Unsupported subscription keys, fields or counter formats stop subscription operations without converting, deleting or replaying state.

| If you see this | Do this |
|---|---|
| `409` or “another getUpdates request” | Stop the other program using this bot; only one receiver may |
| “we do not know you” | Owner runs `refused`, adds the user id to `users` |
| “You post as an anonymous admin…” | Turn off “Remain anonymous”, or allow the chat ([in a group](#in-a-group)) |
| “not understood” | Reply to a session's post, use a known tag, or set a route |
| “route expired or evicted; use #tag” | Start a new message with the session's tag |
| “already chosen: <label>” after a tap | The post has its choice; ask the session to post again |
| “unknown button” after a tap | Tap a button the post shows; the session should post again if this repeats |
| “not delivered; press again” after a tap | Tap again; if it repeats, check that the session exists and allows this agent |
| “delivery uncertain; not sent again” after a tap | Ask the session whether it has the choice; if not, it posts the question again |
| Bot sees no group messages | Run `channel <chat>`: it says [what reaches the bot](#in-a-group) |
| `read` is empty | Send a new message where the bot can see it; older history is not fetched |
| Can read a channel but not post | Give it channel-admin posting permission |
| Repeated handling failures | Administrator checks the runner journal |

## Technical details

<details>
<summary>Reading history</summary>

- `read` returns only messages the bot has seen, oldest first; it does not search Telegram's history.
- Each chat keeps at most 200 messages and 64 KiB of UTF-8 JSON.
- A failed history write is logged and retried on a later flush, without holding up other chats.

</details>
