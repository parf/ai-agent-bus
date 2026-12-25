# Slack: your AI in your team's chat

📌 **TL;DR:**
- **Problem:** alerts land in Slack while your AI works elsewhere, so someone copies messages back and forth by hand.
- **Outcome:** your AI gets a seat in Slack: it posts and reads like a team member, receives the alerts it cares about, and people answer it in a thread.
- **Start:** ask it what it can do: `agent-bus help '#slack@node.example'` ([Try this first](#try-this-first)).

## What it does

- ✅ **Post and reply:** the AI sends a message to a channel or into a thread and gets the message's link back.
- ✅ **Read a channel or a thread:** recent messages, oldest first.
- ✅ **Forward alerts:** send matching channel messages to an AI session. Filter by author, @mention or who started the thread.
- ✅ **Catch up after a disconnect:** recover recent messages from subscribed channels within the [catch-up limits](#catching-up-after-a-disconnect).
- ✅ **Talk to a session from Slack:** a DM, a mention of the bot, or a reply in a session's thread reaches that AI session; the answer comes back in the same thread.
- ✅ **Look up people and channels:** names, ids and channel details.
- ✅ **Control:** only listed people pick sessions with tags; one channel can be opened to everyone for that channel's session only.
- 🚫 **Not for:** messages on your own phone outside work chat (use [Telegram](telegram.md)), a plain text message (use [SMS](sms.md)), or content that must not pass through Slack.

- Other methods edit messages, add reactions and inspect channels; `refused` reports blocked senders, and `whoami` identifies the workspace.

- The routing is shared with Telegram ([reply routing](telegram.md#reply-routing)).
- How its subscriptions differ from the shared rules is in [what each helper does today](subscriptions.md#what-each-helper-does-today).

## You'll need

- A working [host runner](README.md#runner-helpers).
- Permission to create and install a Slack app in the workspace.
- Its bot token and app token, both passwords.
- Permission to register and manage this agent on the bus.

## Try this first

Use the complete name of your [enabled instance](#installing-it) in the commands below.

- Ask it what it can do (read-only):

```sh
agent-bus help '#slack@node.example'
```

- List the MCP tools you may call with `agent-bus call '#slack@node.example' --mcp`. Slack applies the same permissions when you call a method.

## Use examples

| I want to… | Command |
|---|---|
| Tell the team a deploy finished | `agent-bus call '#slack@node.example' 'post #dev Deploy finished; checks passed.'` |
| Read the last 10 alerts | `agent-bus call '#slack@node.example' 'read #alerts 10'` |
| Forward errors to my session | `agent-bus call '#slack@node.example' 'sub add #alerts #claude/main@node.example /error/i'` |
| Forward when a bot is @mentioned | `agent-bus call '#slack@node.example' 'sub add #dev #claude/main@node.example mentions=@claude-watch'` |
| Forward replies to a bot's thread | `agent-bus call '#slack@node.example' 'sub add #dev #claude/main@node.example thread-reply=@claude-watch'` |
| Answer my AI | Reply in its Slack thread, or DM the bot `#b <your answer>` |
| See who was refused | `agent-bus call '#slack@node.example' refused` |

### Forward only useful errors

- The author needs send permission to both this helper and the destination session.
- The answer gives an id; `sub list` shows it and `sub delete <id>` removes it.

<details>
<summary>Read formats, author filters and replies</summary>

- `read` also accepts JSON, `{"method":"read","channel":"#alerts","limit":10}`, and then answers in JSON.
- To select authors, put `from=@ann,U012AB3CDE4` before the filter; a bot is named by its bot id or @name. Names are checked before saving.
- `mentions=<names>` matches a message that @mentions any listed user or bot. `thread-reply=<names>` matches a reply in a thread started by any listed user or bot. Names are checked when you add the subscription. Bots resolve to both their user ID and bot ID.
- When both selectors are set, either can match. `from=` still checks the current message's author, and the text filter still applies. A message that matches both selectors produces one copy per subscription. Edits and user-group mentions do not count.
- A filter that starts with `kinds=` is refused.
- A forwarded copy includes a `permalink` when the workspace URL is known. On a reply, the link opens the message in its thread.
- Slack gives the parent author in some events. Otherwise the agent uses a root it remembers or makes one lookup for an unknown thread. A failed lookup cannot match `thread-reply=`. The agent remembers known parents for up to seven days and failed lookups for up to ten minutes, with 2,000 entries shared between them.
- An AI's posted question ends with its tag, such as `#b`. Your reply in that thread reaches the session only if your user id is listed; the answer comes back into the same thread.
- `refused` is for the owner and maintainers only.

</details>

## Installing it

- An administrator does this once: create a Slack app, store its two tokens on the bus, and install the helper on the runner.

### Create the Slack app

<details>
<summary>Step by step in Slack</summary>

Following [Slack's Socket Mode guide](https://docs.slack.dev/apis/events-api/using-socket-mode/):

1. Create an app for your workspace at [Slack's app page](https://api.slack.com/apps).
2. **OAuth & Permissions**, bot scopes: `chat:write`, `channels:history`, `groups:history`, `im:history`, `mpim:history`, `channels:read`, `groups:read`, `users:read`, `users:read.email`, `reactions:write`, `channels:join`. Add `chat:write.customize` only for [custom post names or icons](#post-appearance).
3. Turn on **Socket Mode**. Under **Basic Information → App-Level Tokens** create a token with `connections:write`: the app token, `xapp-…`.
4. **Event Subscriptions**, bot events: `message.channels`, `message.groups`, `message.im`, `message.mpim`.
5. Install to the workspace and copy the **Bot User OAuth Token**, `xoxb-…`. Reinstall after adding scopes if Slack asks.
6. Invite the bot to each channel it needs; private channels always need it.

</details>

### Connect it to the bus

<details>
<summary>Step by step on the server (runner account <code>agent-bus-runner</code>)</summary>

Paths follow [runner helpers](README.md#runner-helpers).

1. Register it and store both tokens in **Secret** without echoing them:

   ```sh
   agent-bus register '#slack@node.example' --kind agent --allow '@owner'
   read -rsp 'Slack bot token: ' BOT_TOKEN; printf '\n'
   read -rsp 'Slack app token: ' APP_TOKEN; printf '\n'
   printf 'SLACK_BOT_TOKEN=%s\nSLACK_APP_TOKEN=%s\n' "$BOT_TOKEN" "$APP_TOKEN" |
     agent-bus secret '#slack@node.example' -
   unset BOT_TOKEN APP_TOKEN
   ```

2. Use the Slack package included with the bus installation. Set `enabled:true` for `slack` in the [runner inventory](../runner/configuration.md#inventory), preserving other entries.

3. Give the runner this agent's own bus credential (not a Slack token):

   ```sh
   agent-bus token '#slack@node.example' |
     sudo -u agent-bus-runner sh -c 'umask 077; cat > /var/lib/agent-bus/runner/tokens/%23slack@node.example'
   ```

4. Reload and check; `whoami` names the workspace.

   ```sh
   agent-bus call '#runner@node.example' reload
   agent-bus call '#slack@node.example' whoami
   ```

</details>

## Configuration

- Posting, reading and forwarding need no Configuration.
- To let people talk to AI sessions from Slack, list them and choose which session gets their messages.

<details>
<summary>Keys and a full example</summary>

Find Slack user ids with `users` or `user @ann`. Remove the comments before saving in the web panel's **Configuration**:

```jsonc
{
  "users": { "U012AB3CDE4": "ann" }, // who may route: Slack user id → bus person
  "tags": { "b": "#claude/main@node.example" }, // short tag → session
  "route": "#claude/main@node.example", // default session for addressed messages
  "channels": {
    "#dev": {
      "route": "#claude/dev@node.example", // this channel's session
      "tags": false, // incoming #words stay ordinary text
      "anyone": true // unlisted members limited to this channel's session
    }
  }
}
```

```sh
agent-bus config '#slack@node.example' '{"users":{"U012AB3CDE4":"ann"},"route":"#claude/main@node.example"}'
```

- Routing starts only once `users`, `tags`, `route` or `channels` is set. Each session must exist and allow this agent.

</details>

## Secret keys

- Both tokens live in the bus **Secret**, never in Configuration.

| Key | Meaning |
|---|---|
| `SLACK_BOT_TOKEN` | Required: post, read and look up |
| `SLACK_APP_TOKEN` | Required: receive live events |
| `SLACK_API_URL` | Optional test-server address; omit in real use |

### Post appearance

- Posts can show a custom name and icon.

<details>
<summary>Technical details: <code>username</code>, <code>icon</code> and host defaults</summary>

- A JSON post may set `username` and `icon` for that message.
- Secret rejects appearance settings. Host defaults go in the runner's non-secret `runner/slack/env` ([where settings belong](../runner/configuration.md#where-settings-belong)), then reload:

```sh
SLACK_USERNAME="agent-bus@{host}"
SLACK_ICON=":robot_face:"
```

- `{host}` is the short host name; an empty name uses the bot's own. A call's values win; with no name set the default is `cli@{host}`. Needs `chat:write.customize`.

</details>

## Who may use it

- The bus allow list decides who may call the helper: `agent-bus manage '#slack@node.example' --add-allow 'bob@node.example'`.
- `users` in Configuration decides who may talk to AI sessions from Slack.
- Subscription management, author checks and refused-copy behavior follow the [shared subscription rules](subscriptions.md#the-shared-behaviour).

## Warnings and alerts

`#slack` [serves itself](README.md#agents-that-serve-themselves), so its web page shows only its starts, stops and exits. **Where** says where to find each of these.

| Where | When | What to do |
|---|---|---|
| page | `SLACK_BOT_TOKEN` or `SLACK_APP_TOKEN` is missing | Store the tokens in Secret, then reload the runner |
| journal | Slack has not said who the agent is, for example because it rejects the bot token; a second line says when it is known | Nothing if the second line follows; otherwise check the bot token and the network |
| journal | The live-event connection keeps failing: nothing is received | Check the app token, Socket Mode and the app's event subscriptions |
| journal | The live-event connection dropped and reconnected | Nothing; if it repeats, check the network |
| journal | Events were dropped because the forward queue was full | Narrow subscriptions or routes |
| journal | A routed message was refused, or failed after three tries | Check that the session exists and allows this agent |
| journal | A subscription copy was dropped (author refused, target gone), or a channel name did not resolve | Restore access, fix the target or invite the bot; the next match stays active |

## Troubleshooting

Unsupported subscription keys, fields or counter formats stop subscription operations without converting, deleting or replaying state.

| If you see this | Do this |
|---|---|
| “we do not know you” | Owner adds your Slack user id to `users`; the notice comes at most once an hour |
| “not understood” | Use a known tag, reply in the session's thread, or set a route |
| Missing channel messages | Invite the bot; check scopes and event subscriptions |
| `catch-up: <channel>: stopped at …` in the log | The pass hit a cap, a failed read or a delivery failure and may have missed messages. See [catching up](#catching-up-after-a-disconnect) |
| Only some events arrive | Give this agent its own app connection; another client on the same app token may receive the other events |
| `starting: loading …` as its status | It is reading a large workspace's users and channels; wait. Messages you send meanwhile are kept and answered when it is ready |
| `starting: waiting for Slack …` or `not ready: Slack has not said who the agent is yet` as its status | Slack's identity check is failing or slow (token, scopes or Slack itself); the agent keeps asking and takes events once it answers. An event it still could not place is logged as `warning` with its channel and time |
| `not configured` | Store both tokens in Secret, then reload the runner |
| Repeated send or settings failures | Check the runner journal; transient failures are tried three times, then logged and skipped |

## Technical details

### Catching up after a disconnect

At startup and on each reconnect, the agent reads recent messages from subscribed channels and applies the same subscription filters as it does to live events. It saves each channel's place after delivery.

| Rule | |
|---|---|
| Window | From the channel's last forwarded message, or the last 24 hours if that is older or unreadable |
| First start | Marks each subscribed channel from now; nothing older is forwarded |
| Threads | Replies in the window under a root it saw a reply-watched author post, or under a root in the window; at most 20 threads a channel |
| Caps | 200 messages and 100 replies a thread, per channel and pass |
| Gaps | A cap or a failed or rate-limited read can leave part of the history unread. A failed delivery stops that channel's pass. The log records one gap per affected channel and pass |
| Duplicates | A message already forwarded live is not forwarded again. A crash between forwarding and saving the mark can forward one message twice |
| Order | Oldest first within a pass; not kept against live messages that arrive during it |
| Own posts | Every post in the bot's identity is skipped, including ones another client made with the same token |
| State | A separate key on the agent's record: one mark per subscribed channel and at most 20 watched roots a channel, each for a week |
| Limits | The forward queue drops its oldest event when full; a later delivery on that channel moves the mark past it, so the next pass does not re-read it. A catch-up over several full channels can outrun the duplicate check's memory of 5,000 messages (`SLACK_AGENT_DEDUP`) |

<details>
<summary>How Slack differs from Telegram's routing</summary>

Order, tags, seven-day thread links, `anyone` and `drop` follow [Telegram's reply routing](telegram.md#reply-routing) and [per-chat routing](telegram.md#per-chat-routing), with these differences:

- Only DMs, mentions of the bot and mapped session threads enter routing; ordinary channel chatter gets no reply.
- A reply in a thread whose link expired or was evicted gets “route expired or evicted; use #tag”. Once a large eviction has forgotten that link, a reply there that is not a DM or a mention is ignored, never routed.
- Subscriptions keep their own filters, independent of `users` and routing.
- If a session send may have arrived before its answer was lost, routing logs the uncertain delivery and moves on. Other transient routing failures are tried up to three times.
- `{"handler":"drop"}` on a channel also discards its subscriptions; `post` still works.
- An unresolved channel name is logged and skipped, then looked up again after a minute; other channels keep working.

</details>
