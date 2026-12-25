# Nextcloud Talk (NC Talk): your AI in your own chat server

📌 **TL;DR:**
- **Problem:** your AI gets stuck on a question ("deploy now?") while you are away, and your team's chats must stay on your own server.
- **Outcome:** it asks in Nextcloud Talk; you press **Reply** and your answer goes back to the same AI conversation.
- **Start:** ask it what it can do: `agent-bus help '#nc-talk/office@node.example'` ([Try this first](#try-this-first)).

## What it does

- ✅ **Questions and updates where you chat:** the AI writes to a person or a group in Talk.
- ✅ **Answers back to the right session:** Reply to its message, or mention its account with a session's tag, such as `#b`.
- ✅ **Read a conversation:** the latest messages, from the server's own history.
- ✅ **React, correct, take back:** a session can add a reaction to any message, and edit or delete [what it posted itself](#edit-or-delete-a-post).
- ✅ **Forward alerts:** matching messages of a conversation go to an AI session, those of bots and guests too.
- ✅ **Notice more than messages:** a session can also hear of [edits, deletions, reactions and members](#edits-reactions-and-members).
- ✅ **A short stop loses nothing:** messages of the last 24 hours are handled when it is back.
- ✅ **Control:** only people you list may pick sessions; a conversation can be limited to one session, or ignored.
- 🚫 **Not for:** files and calls; a team that lives in [Slack](slack.md); or a phone without Talk (use [Telegram](telegram.md) or [SMS](sms.md)).

- One instance is one Nextcloud account. A second account or server is a second instance.

## You'll need

- The [host runner](README.md#runner-helpers) and permission to manage it.
- A Nextcloud server with Talk 16 or later, which Nextcloud 26 brought, and an account there that belongs to the agent alone, never to a person.
- An AI session on the bus that may receive your replies.

## Try this first

Use the complete name of your [enabled instance](#installing-it) in the commands below.

- Ask it what it can do (read-only):

```sh
agent-bus help '#nc-talk/office@node.example'
```

- See its account and server, and whether messages arrive (read-only):

```sh
agent-bus call '#nc-talk/office@node.example' whoami
```

## Use examples

| I want to… | Command |
|---|---|
| Ask Ann in a group, so that Talk notifies her | `agent-bus call '#nc-talk/office@node.example' 'post #team @ann deploy now?'` |
| Answer my AI | In Talk, **Reply** to its message |
| Give a session a task from a group | In Talk, mention the account and use the session's tag: `@AI office #b check the backup` |
| See the last five messages | `agent-bus call '#nc-talk/office@node.example' 'read #team 5'` |
| Answer a certain message (JSON only) | `… '{"method":"post","channel":"#team","reply_to":4711,"text":"Done."}'` |
| Show that a message was seen | `… 'react #team 4711 👍'` |
| Correct or take back what this session posted | `… 'edit #team 4711 Deploy at five'`, `… 'delete #team 4711'` |
| Find conversations, and the people in one | `… channels`, `… 'users #team'` |
| Forward errors to a session | `… 'sub add #team #claude/main@node.example /error/i'` |
| Tell a session who reacts to its posts, and who joins or leaves | `… 'sub add #team #claude/main@node.example kinds=reactions,members'` |
| List or remove forwards | `… 'sub list'`, `… 'sub delete <id>'` |

<details>
<summary>Names, texts and formats</summary>

- A conversation is an alias from the [Configuration](#configuration), such as `#team` or `@ann`, or `#` and its token, such as `#abcd1234`. The token is the last part of the conversation's address in the browser. `channels` lists them all, written as every call and the Configuration take them.
- Without a conversation, `post`, `read`, `users`, `react`, `edit` and `delete` take the `default` one.
- The number of a message is in the answer to `post`, and `read` puts it in front of each message.
- A text can be Markdown. `@ann` mentions the user `ann`, and `@all` everybody in the conversation.
- `read` shows ordinary messages only. Its JSON form, `{"method":"read","channel":"#team","limit":5}`, adds the date and the message it replies to.
- Filter subscriptions by message text. The text command names and refuses an initial `from=`, `mentions=` or `thread-reply=` selector.
- `kinds=` follows the target directly, before the filter: one or more [kinds](#edits-reactions-and-members) with commas between them. In JSON it is a list: `{"method":"sub.add","channel":"#team","target":"#claude/main@node.example","kinds":["messages","edits"],"filter":"/deploy/i"}`. On the agent's web page it is the field **Kinds** of the subscription form.
- Subscription management, author checks and refused copies follow the [shared subscription rules](subscriptions.md#the-shared-behaviour).

</details>

## Installing it

- An administrator does this once: make an account for the agent in Nextcloud, store its app password on the bus, enable the helper on the runner, then list the people allowed to use it.

### Create the account

<details>
<summary>Step by step in Nextcloud</summary>

1. As a Nextcloud administrator, create an account for the agent, such as `ai-office` with the display name “AI office”. It needs no administrator rights.
2. Sign in as that account, for example in a private browser window. Open **Personal settings → Security**; under **Devices & sessions** enter an app name such as `agent-bus` and press **Create new app password**. It is shown only once: keep the page open until the password is stored.
3. In Talk, as yourself, start a conversation with the account, or add it to the participants of a group. It reads and writes only in conversations it is in.

</details>

### Connect it to the bus

<details>
<summary>Step by step on the server (runner account <code>agent-bus-runner</code>)</summary>

Paths follow [runner helpers](README.md#runner-helpers).

1. Register it and store the login in **Secret**, without echoing the app password:

   ```sh
   agent-bus register '#nc-talk/office@node.example' --kind agent --allow '@owner'
   read -rsp 'App password: ' APP_PASSWORD; printf '\n'
   printf 'TALK_USER=%s\nTALK_APP_PASSWORD=%s\n' 'ai-office' "$APP_PASSWORD" |
     agent-bus secret '#nc-talk/office@node.example' -
   unset APP_PASSWORD
   ```

2. Say where your Nextcloud is. Plain `http://` is accepted only for a server on the runner's own host. Its loopback address is asked directly, whatever proxy the environment names.

   ```sh
   agent-bus config '#nc-talk/office@node.example' '{"server":"https://cloud.example"}'
   ```

3. Use the `nc-talk` package included with the bus installation. Add an [inventory](../runner/configuration.md#inventory) entry to `/var/lib/agent-bus/runner/agents.json`, keeping other entries:

   ```json
   {"nc-talk": {"name": "#nc-talk/office@node.example", "enabled": true}}
   ```

4. Give the runner this agent's own bus credential (not the app password):

   ```sh
   agent-bus token '#nc-talk/office@node.example' |
     sudo -u agent-bus-runner sh -c 'umask 077; cat > /var/lib/agent-bus/runner/tokens/%23nc-talk%2Foffice@node.example'
   ```

5. Reload and check; `whoami` names the account and the server. If `reload` reports the state `unconfigured`, the Secret or `server` is missing: the runner's journal says which. Fix it and reload.

   ```sh
   agent-bus call '#runner@node.example' reload
   agent-bus call '#nc-talk/office@node.example' whoami
   ```

6. Look up the conversations and the ids of the people, and put them in the [Configuration](#configuration) as you see them there:

   ```sh
   agent-bus call '#nc-talk/office@node.example' channels
   agent-bus call '#nc-talk/office@node.example' 'users #abcd1234'
   ```

7. Write to the account in Talk. Your message reaches the session you set as `route`; “we do not know you” means that you are not in `users`.

</details>

## Configuration

- Configuration says where your Nextcloud is, who may use the agent from Talk, what its conversations are called and which AI session gets the messages.
- Changes apply on the next message.

<details>
<summary>Keys and a full example</summary>

| Key | Meaning |
|---|---|
| `server` | Required: the address of your Nextcloud, such as `https://cloud.example` or `https://example.org/nextcloud` |
| `default` | The conversation used when a call names none |
| `aliases` | Names for conversations: `#team` or `@ann` → `#` and its token |
| `users` | Who may pick sessions from Talk: Nextcloud user id → bus person |
| `tags` | Short tag → session; other sessions get a tag when they first post |
| `route` | The session that gets a message for the agent when nothing else decides |
| `chats` | [Settings of one conversation](#settings-of-one-conversation), by alias or `#` and token |
| `max_polls` | How many conversations are [watched live](#how-messages-arrive), 1 to 100; default 10 |

```json
{
  "server": "https://cloud.example",
  "default": "#team",
  "aliases": {"#team": "#abcd1234", "@ann": "#wxyz5678"},
  "users": {"ann": "ann", "bob.lee": "bob"},
  "tags": {"b": "#claude/main@node.example"},
  "route": "#claude/main@node.example",
  "chats": {
    "#team": {"route": "#claude/dev@node.example"}
  }
}
```

- Each session must exist and allow this agent.
- User ids are the ones `users` and `refused` show, letter by letter.

</details>

### Reply routing

- Talk shares [Telegram's reply routing](telegram.md#reply-routing): the order, tags, seven-day reply links and split answers are the same.
- In a group the agent reacts only when you **mention its account** or **Reply** to a session's message. One-to-one, everything you write is for it.
- Everything else in a group goes to matching subscriptions alone and is never answered.

<details>
<summary>Technical details: who reaches what</summary>

| Who writes | What it reaches |
|---|---|
| A user in `users` | The session they replied to, else the one whose tag they used, else matching subscriptions, else the conversation's `route`, else the global `route` |
| Another user of the server | Matching subscriptions; otherwise “we do not know you”, at most once an hour |
| A guest, or a person of another server or network | Matching subscriptions; no answer |
| A Talk bot | Matching subscriptions only |

- With `"anyone": true` on a conversation, people who are not listed reach that conversation's `route`, or the session whose message there they replied to. A bot never does.
- Only a user of your server has a plain id. All others carry their kind, such as `guests/1a2b3c` or `bots/bot-4d5e`, so none of them can pass for a listed person.
- A moderator can change other people's messages in Talk. A changed message counts as written by whoever changed it last, so nobody can put words into a listed person's mouth. A Reply to a session's message that somebody else changed is not passed on, and the chat says so: to a listed person every time, to anybody else at most once an hour in that conversation. That limit is not per person, because a guest gets a new id on every visit.
- A session sees who wrote: `[ann (Talk)] text`, or `[Talk user guests/1a2b3c (Talk)] text` for somebody who is not listed. The further lines of such a text are indented, so none of them can look like another person's message.
- A refused Reply to a session's message sends that session a notice with the conversation, the message, the sender's id and name and the reason, never the text; at most once an hour per conversation and session.

</details>

### Settings of one conversation

- An entry in `chats` gives a conversation a session of its own (`route`), opens it to everybody there (`"anyone": true`), keeps `#words` ordinary text (`"tags": false`), or ignores what is written and done in it (`{"handler": "drop"}`; `post` still works).
- The rules are those of [Telegram's chats](telegram.md#per-chat-routing).
- ⚠️ Two agents that hear each other can answer each other without end. Do not list another agent's account in `users`, and do not set `"anyone": true` where two agents are.

### Edits, reactions and members

- A subscription forwards new messages. With `kinds=` it forwards what else is done in the conversation, instead or as well.

| Kind | What the session gets |
|---|---|
| `messages` | New messages, as without `kinds=` |
| `edits` | `[edit] #team ann edited message 4711: deploy at five`. Needs Talk 19 or later on the server |
| `deletions` | `[deletion] #team ann deleted message 4711` |
| `reactions` | `[reaction] #team ann added 👍 to message 4711`, only for messages of the agent's own account |
| `members` | `[member] #team ann added bob, carl`; also `removed`, `joined` and `left` |

- A reaction usually arrives within half a minute, everything else as fast as a message.
- ⚠️ The people in a conversation do not see that a session receives their edits and deletions. If you subscribe to them, tell the people there.

<details>
<summary>Technical details: the start, the filter and what is left out</summary>

- Like every subscription, it begins when you add it. The agent therefore reads the conversation to its end first; when it cannot, it says why and adds nothing.
- The filter looks at the new text of an edit. For the other kinds it looks at the words after the conversation's name, such as `ann left`.
- When a moderator changes or deletes somebody else's message, the line says whose it was: `[edit] #team bob edited message 4711 by ann: …`.
- An edited text is shown only while it is the words of whoever edited it. Otherwise the line ends with `(changed again since)` or `(deleted since)`.
- Talk does not say which reaction was taken back: `[reaction] #team ann took back a reaction to message 4711`. One taken back before the agent has read it is not reported.
- Never reported: what the agent's own account does, reactions to other people's messages, and the coming and going of guests and of people who use a public link.
- All of this goes to subscriptions alone. It never picks a session, and nobody is answered.
- A message is forwarded as JSON, which starts with `{`; everything else as one line, which starts with `[`. Further lines of an edited text are indented, and an id with a space or another unusual character stands in quotes, so nobody can write what looks like such a line.

</details>

### Edit or delete a post

- A session can edit and delete **only what it posted itself**, its answers to people included. Everybody else is refused, the owner too: “message 4711 in #team is not on record as your post”.
- The record of a post ends after seven days, or earlier when very much is posted. Later, delete the message in Talk.
- An edit replaces the whole text, and the session's tag stays under it. Talk allows it for 24 hours, from Talk 19 on, and shows people that the message was edited.
- Talk before version 19 deletes a message only within 6 hours after it was posted.
- A reaction stays: the agent cannot take it back.

### How messages arrive

- Conversations in use are watched live, and a message is there in a second or two. In use are those with a subscription or a `route` of their own, and those a session wrote to in the last seven days.
- All others are looked at every 10 seconds.

<details>
<summary>Technical details: stops, limits and the load on your server</summary>

- Each conversation watched live keeps one request open on the Nextcloud server, as an open Talk window does. `max_polls` limits them; the most recently active conversations come first, and a warning names those that are looked at every 10 seconds instead. That look notices messages only: [edits, reactions and members](#edits-reactions-and-members) there wait for the next message, and are lost when none comes for 24 hours.
- In the server's logs every request carries the name `agent-bus-nc-talk/` and the version of the bus.
- The first start begins from now. In a conversation the account is added to later, it begins at that moment.
- After a stop, messages of the last 24 hours are handled in order. Older ones are skipped, and the log says how many.
- The agent keeps its place in at most 5,000 conversations over a restart: first those with unread messages, then those in use, then the most recently active. In any other it goes on from its last look at the list, so what was written there meanwhile still arrives; a message, an edit or a reaction from the 30 seconds before that look can arrive twice.
- The account's own messages are never handled, wherever they were written.
- A conversation that lives on another Nextcloud server is not used, because only that server says who wrote there. Do not accept such an invitation for the account.
- Calls are not handled. Files arrive as their name.

</details>

### Limits and errors

- A post is sent once. When the server's answer is lost, the caller is told that the message may have been posted. After a lost answer to `react`, `edit` or `delete`, asking again does no harm.
- **A refused login is tried twice, a minute apart, and then not again** until you change the Secret or `server`, however often the agent restarts. Going back to an earlier Secret is a change too. Nextcloud counts refused logins for your whole address, so more tries could shut out everybody behind it. Until then every call that needs the server says at once when the login was refused. When you revoke a login that worked, the requests already under way are refused on top of these two: those of the conversations watched live (at most `max_polls`), a look at the list, and the calls of that moment.
- The login goes only to `server`: a redirect is refused, and the server's certificate must be one that the runner's host trusts.
- The server limits the length of a text, usually to 32,000 characters. A session's long answer is split into at most eight messages.
- A message that cannot be delivered is tried three times, then logged and skipped. One the bus may have delivered is not sent again.

## Secret keys

| Key | Meaning |
|---|---|
| `TALK_USER` | Required: the login name of the agent's account |
| `TALK_APP_PASSWORD` | Required: an app password of that account, never its login password |

## Who may use it

- The bus allow list decides who may call the helper: `agent-bus manage '#nc-talk/office@node.example' --add-allow 'bob@node.example'`.
- ⚠️ Everybody on that list can read every conversation the account is in, and write there as the account. Add the account only where all of them may read, or run a second instance with its own account.
- The `users` list decides who may talk to AI sessions from Talk.
- Only the owner and maintainers may use `refused`. Each author manages their own subscriptions; direct Owners and Maintainers manage all.

## Warnings and alerts

`#nc-talk` [serves itself](README.md#agents-that-serve-themselves), so its web page shows only its starts, stops and exits, and one alert that it writes there itself. **Where** says where to find each of these.

| Where | When | What to do |
|---|---|---|
| page | A Secret key or `server` is missing, or the Configuration is malformed at start, so it does not run | Fix what the journal names, then reload the runner |
| page | “stopped: the server refused the login (401)”: it was refused twice, so nothing arrives and nothing can be read or posted. Each restart writes it again, until a notice says that the server accepts the login | Check `TALK_USER`, create a new app password and store both; the agent takes them within ten seconds |
| journal | Nothing arrives now: the server refuses the login, fails, limits requests or cannot be reached; a second line says when receiving goes on | Nothing if the second line follows; otherwise fix what the line names |
| journal | One conversation is not read now, for example because its lobby is closed | Let the account in; a second line says when it is read again |
| journal | The Configuration names a conversation that the account is not in | Correct the name, or add the account there |
| journal | More conversations are in use than `max_polls` | Raise it if your server can take more open requests |
| journal | The account is in more conversations than the agent [keeps its place in](#how-messages-arrive); said once an hour | Remove it from those it does not need. The line says whether a restart would skip unread messages |
| journal | Messages older than 24 hours were skipped after a stop | Read them in Talk |
| journal | A routed message was refused, or failed after three tries | Check that the session exists and allows this agent |
| journal | A Reply was not passed on, because somebody else changed the session's message | Ask that moderator; the person who replied can use the session's tag |
| journal | A subscription copy was dropped (author refused, target gone) | Restore access or fix the target; the next match stays active |

## Troubleshooting

| If you see this | Do this |
|---|---|
| “the server refused the login (401)” | Check `TALK_USER`, create a new app password and store both. If the login was right all along, [try it again](#try-the-same-login-again) |
| “write a conversation with #, as channels shows it” | Change the Configuration as the line says: it has each one the way it must be written |
| “the server redirects elsewhere” | Set `server` to the address it redirects to |
| “the server's Talk 15 is too old” | Update Nextcloud: receiving needs Talk 16 or later |
| “something in front of the server removes the header” | Let the proxy in front of Nextcloud pass the headers of its answers that begin with `X-` |
| “Talk's version could not be read” | Fix what the line names at its end; the next line then says whether Talk is too old or a header is removed |
| “Nextcloud Talk is not there for the account” | Enable the Talk app, or let the account use it in Talk's administration settings |
| “the account is not in #team” | Add the account to that conversation |
| “is not on record as your post” | Ask the session that posted it, or delete it [in Talk](#edit-or-delete-a-post) |
| “the server cannot edit messages” | Update Nextcloud: an edit needs Talk 19 or later. Or delete the post and write it again |
| “we do not know you” | The owner runs `refused` and adds the user id to `users` |
| It does not react in a group | Mention the account, or Reply to a session's message |
| “I did not understand where to send this” | Reply to a session's message, use a known tag, or set a `route` |
| “somebody else changed the message you replied to” | A moderator edited the session's message: check what it asked, then write with the session's tag |
| “route expired or evicted; use #tag” | Start a new message with the session's tag |
| Messages arrive some seconds late | See [how messages arrive](#how-messages-arrive) |

### Try the same login again

- A refused login is tried again when its Secret has changed, and a comment line is a change. This adds one and shows nothing of the Secret:

```sh
OLD=$(agent-bus secret '#nc-talk/office@node.example') &&
  printf '%s\n# tried again: %s\n' "$OLD" "$(date)" | agent-bus secret '#nc-talk/office@node.example' -
unset OLD
```
