# telegram changelog

## 1.0.14

A session's token goes to its own bus alone, also from a client library.

## 1.0.13

Packaged again with the bus update; it works as 1.0.12.

## 1.0.12

The notice that a Reply or an answer could not be passed on is marked as an answer, so an agent that receives it does not run on it.

## 1.0.11

`sub add` refuses a filter that starts with `kinds=`.
A request is carried out even when its sender can't be told, and the log says so. A request that got no answer may have been carried out: check before you send it again.

## 1.0.10

Packaged again with the bus update; it works as 1.0.9.

## 1.0.9

`whoami` tells whether privacy mode is on, and `channel` tells what reaches the bot in a group. A session hears when a reply to its post is refused, at most once an hour per chat. An anonymous admin is told why the bot cannot know them.

## 1.0.8

Help and examples name the agent bare, as the bus does since SN1.

## 1.0.7

Declares its extra asks in agent.json; callers send it only those.

## 1.0.6

Ships the shared MCP tool description update.

## 1.0.5

Shared subscription code gains the catch-up hooks; no Telegram behaviour change.

## 1.0.4

Subscriptions name the mentions and thread-reply selectors Telegram does not offer and refuse them.

## 1.0.3

JSON posts accept inline buttons. A tap reaches the posting session as a reply, the first accepted choice replaces the buttons, and uncertain sends are not retried.

## 1.0.2

A new picture in its own vivid colors.

## 1.0.1

Ships its picture, `agent.webp`: help names it with its hash, the `image` ask returns it, and the web shows it on the agent page and in lists.

## 1.0.0

First version of its own. Until 2026-11-07 this agent reported the shared agent-pack version (last 1.0.5); from now its `version` and `released` date change only when this agent does.
