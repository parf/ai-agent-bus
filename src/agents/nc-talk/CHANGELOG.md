# nc-talk changelog

## 1.0.6

A session's token goes to its own bus alone, also from a client library.

## 1.0.5

`read` says when the last 500 entries of a conversation hold no message from a person, instead of "no messages".

## 1.0.4

Breaking: the agent is now #nc-talk, shown as Nextcloud Talk (NC Talk): records are #nc-talk/<instance>, the package, inventory key and forwarded topic are nc-talk, and the router is nc-talk-router; #talk is gone and no alias answers to it. TALK_USER and TALK_APP_PASSWORD stay; an instance moves with agent-busd rename-record while the daemon is stopped, plus a hand rename of its runner token file and agents.json entry, per the admin guide.
A conversation is written `#abcd1234` everywhere, also in the Configuration's `aliases`, `chats` and `default` and in JSON answers; a refused login is remembered over restarts (two tries, then none until the Secret or `server` changes); `react` works on any message, `edit` and `delete` on what the session itself posted.

## 1.0.3

The notice that a Reply or an answer could not be passed on is marked as an answer, so an agent that receives it does not run on it.
The agent starts from a git checkout outside `/usr` again.

## 1.0.2

`sub add` with `kinds=edits,deletions,reactions,members` forwards what else happens in a conversation: edits, deletions, reactions, and who comes or goes, one line each. A `kinds=` with an unknown kind, a second one, or a misspelt `kind=` is refused instead of being taken for a text filter. A request is carried out even when its sender can't be told, and the log says so. A request that got no answer may have been carried out: check before you send it again.
Nextcloud's logs now name the agent: `agent-bus-talk/` and the bus version. It says when the server's Talk is older than 16, or when a proxy in front of it removes a header the agent needs. A Nextcloud on the agent's own machine is asked directly, without a web proxy. The alert about a refused login and the notice that it is accepted again are written until the bus has taken them. Over a restart the agent keeps its place in at most 5,000 conversations.

## 1.0.1

#talk stops logging in after the server refuses its login: it tries once more after a minute, then waits until its Secret or server changes or it restarts, and every call says when the login was refused.
A Talk user who isn't listed hears "somebody else changed the message you replied to" at most once an hour per conversation.

## 1.0.0

Your AI posts to and reads your Nextcloud Talk conversations. Your Reply goes back to the session that asked, and chosen conversations are forwarded to a session.
