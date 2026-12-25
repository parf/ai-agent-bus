# The Nextcloud Talk (NC Talk) agent

📌 **TL;DR:** The agent serves itself and long-polls one Nextcloud account's Talk conversations. It
bundles the shared session router and subscription engine; positions and routes persist in its own KV.
User instructions live in the [NC Talk guide](../../../docs/agents/nc-talk.md).

## Files

| File | Holds |
|---|---|
| `nc-talk.ts` | The start, the methods and the one way an answer leaves |
| `talkapi.ts` | One request: login header, deadline, retries, the stop after a refused login |
| `receive.ts` | The list loop, long polls, positions, catch-up |
| `message.ts` | Who wrote and what it says; everything in a message comes from strangers |
| `routing.ts` | What reaches the shared router, and what only subscriptions |
| `config.ts`, `parse.ts`, `render.ts`, `help.ts` | Configuration, the two call forms, answers, help |

## The rules that must hold

- A person is `<id>` only as a user of this server; every other kind is `<kind>/<id>`, and no `users` key can hold a `/`.
- The account's own messages are dropped by kind and id, and nothing is read before the server has said that id.
- Whoever edited a message last is the one who says it: a moderator may change other people's words, and the message still names its first author. A Reply to a session's post that somebody else changed goes nowhere.
- A session edits and deletes only what the router has on record as its own post, and a refusal comes before any request. The server cannot tell: every post is the account's, and a moderator may change everybody's. Another session's edit would look like the author's own, and a person's “yes” would then answer words that the session never wrote.
- A conversation that lives on another server is not used: who wrote there is only what that server says.
- Names are chosen by strangers: they are quoted in lists and inside a text, and cut to plain letters in lines a session reads.
- Only a session's post brings a conversation into use. A notice to a stranger does not, so nobody can fill the polls with conversations of their own.
- No conversation keeps the others from being read: a turn ends after 20 pages, and the one that has waited longest is next.
- A placeholder is filled once, from the message's own parameters.
- The server shows a post to people before it answers the agent, so a Reply waits for the posts under way before it is routed.
- Messages the server hides count in a page and are not in it: only a 304 says that nothing more is there.
- Each change of the Secret or `server` brings at most two refused logins, however many callers and restarts there are: one request alone tries the login, and once more after a minute. That second try counts as refused before it is sent, so an agent that ends meanwhile does not try a third time. Only the requests under way come on top: those of a login that ends in use, and a first try whose answer the agent does not live to hear.
- What the server said belongs to the login's object, so `login()` returns the same one until the Secret's SHA-256 or the server changes. Only the last refusal is kept: going back to an earlier Secret is a change like any other.
- A refusal that nobody hears would be repeated without end. So the login check waits 40 seconds, longer than Nextcloud holds back an answer, and a request that got none is followed by that check. Unlike other reads it is not sent again after a 5xx: a proxy that gives up early says so while the server holds back a refusal. Behind one like that the refusals do not end, because only a 401 stops the agent: silence and errors never do.
- A conversation is `#` and its token in everything a person or a session writes or reads. Only inside the agent the token is bare.
- A stranger's notice is limited per conversation, never per person: a guest has a new id on every visit.
- The login, an address and a stack are in no answer and no log line. The login goes to `server` alone; a redirect is an answer.
- `GET room/<token>` is never called: a wrong token there counts as an attack on the server ([brute-force protection](https://docs.nextcloud.com/server/latest/admin_manual/configuration_server/bruteforce_configuration.html)).

## Positions

- One KV value, `offset`, holds the server, the account, the time of the last list and each conversation's position. The subscription port refuses to work beside a key it does not know.
- The same value holds the refusal that stands for the login (`refused`) and whether the agent's page has an alert that no notice followed (`alert`). It is read before the first request; before the first list there is nothing else in it.
- A position is the id the server gave last, which can be a system message, never the conversation's last ordinary one.
- At most `storedAtMost` positions are stored, because past the store's limit for one value every save would fail. One that is left out goes on after a restart from the last list, which loses nothing where all was read by then. So `kept` takes the unread conversations first, then those in use, whose polls run ahead of the list, then the most recently active.
- The list shows changes by the second, so each look goes back 30 seconds. A conversation that hides its last message is read when its time changes.

## Tests

- `fake-talk.ts` is the server all tests use. `shape.ts` states the points of the real answers the agent relies on; `shape.test.ts` runs it against the fake, and the same function runs against a real server by hand, in a conversation made for it.
- `agent.test.ts` starts the whole agent beside a real daemon.
- `.ai-team/tests/nc-talk-mutants.py` breaks one rule at a time and sees the test named for it fail. After a change here, its `--check` names the entries that no longer fit; a new rule gets an entry of its own.
