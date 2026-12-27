# discord changelog

## 1.0.12

A session's token goes to its own bus alone, also from a client library.

## 1.0.11

The notice that a Reply or an answer could not be passed on is marked as an answer, so an agent that receives it does not run on it.

## 1.0.10

A request is carried out even when its sender can't be told, and the log says so. A request that got no answer may have been carried out: check before you send it again.

## 1.0.9

When the bot refuses somebody, a name in its notice holds letters only, and a full refusal list keeps its hour.

## 1.0.8

Declares its extra asks in agent.json; callers send it only those.

## 1.0.7

Ships the shared MCP tool description update.

## 1.0.6

The Discord guide is an alpha user page, tested only against a fake Discord.

## 1.0.5

Shared subscription code gains the catch-up hooks; no Discord behaviour change.

## 1.0.4

Subscriptions gain mentions and thread-reply selectors, with a cached one-lookup thread parent.

## 1.0.3

Ships updated shared media, reply routing and mount-prefixed names.

## 1.0.2

A new picture in its own vivid colors.

## 1.0.1

Ships its picture, `agent.webp`: help names it with its hash, the `image` ask returns it, and the web shows it on the agent page and in lists.

## 1.0.0

First version of its own. Until 2026-11-07 this agent reported the shared agent-pack version (last 1.0.5); from now its `version` and `released` date change only when this agent does.
