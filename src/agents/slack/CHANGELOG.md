# slack changelog

## 1.0.13

A session's token goes to its own bus alone, also from a client library.

## 1.0.12

Packaged again with the bus update; it works as 1.0.11.

## 1.0.11

The notice that a Reply or an answer could not be passed on is marked as an answer, so an agent that receives it does not run on it.

## 1.0.10

`sub add` refuses a filter that starts with `kinds=`.
A request is carried out even when its sender can't be told, and the log says so. A request that got no answer may have been carried out: check before you send it again.

## 1.0.9

When the bot refuses somebody, a name in its notice holds letters only, and a full refusal list keeps its hour.

## 1.0.8

Help and examples name the agent bare, as the bus does since SN1.

## 1.0.7

Declares its extra asks in agent.json; callers send it only those.

## 1.0.6

MCP tools are filtered to the caller; maintainer tools are hidden from plain callers in the list and on direct calls.

## 1.0.5

Catches up on start and every reconnect: reads after the saved mark, dedupes against live events, saves the mark after delivery; capped at 24 h and 200 messages per channel.

## 1.0.4

Subscriptions forward by mentions= (any @bot or user) and thread-reply= (replies under threads a given author started), event driven, with a permalink on every copy.

## 1.0.3

Stops forwarding retries when the send outcome is uncertain and ships the updated shared reply router.

## 1.0.2

A new picture in its own vivid colors.

## 1.0.1

Ships its picture, `agent.webp`: help names it with its hash, the `image` ask returns it, and the web shows it on the agent page and in lists.

## 1.0.0

First version of its own. Until 2026-11-07 this agent reported the shared agent-pack version (last 1.0.5); from now its `version` and `released` date change only when this agent does.
