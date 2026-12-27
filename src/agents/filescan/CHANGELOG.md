# filescan changelog

## 1.0.16

A session's token goes to its own bus alone, also from a client library.

## 1.0.15

A request is carried out even when its sender can't be told, and the log says so. A request that got no answer may have been carried out: check before you send it again.

## 1.0.14

No change; number only.

## 1.0.13

Restarts after losing the bus at startup; a configuration error still stops it.

## 1.0.12

The bundled bus client can name who a bigfile read is for; no change in what this agent does.

## 1.0.11

Help and examples name the agent bare, as the bus does since SN1.

## 1.0.10

Status carries tracked_digest: the file count and a sha256 over each tracked path and fingerprint, for subscriber drift checks.

## 1.0.9

Ships the client that checks its own-realm name through the daemon.

## 1.0.8

Declares its extra asks in agent.json; callers send it only those.

## 1.0.7

Ships the client update that exposes reader counts without changing send.

## 1.0.6

Adds confirms subscriptions and gives RAG its own delivery waits. Settles ambiguous delivery and continues replay when a large call finishes.

## 1.0.5

A new subscription and a backlog are delivered at once, and a file the subscriber refuses steps aside instead of holding up the rest.

## 1.0.4

Its bundled Python client waits at the bus for a reply or the next message instead of polling.

## 1.0.3

Its bundled Python client can keep schedules: timed messages fired by the bus.

## 1.0.2

A new picture in its own vivid colors.

## 1.0.1

Ships its picture, `agent.webp`: help names it with its hash, the `image` ask returns it, and the web shows it on the agent page and in lists.

## 1.0.0

First version of its own. Until 2026-11-07 this agent reported the shared agent-pack version (last 1.0.5); from now its `version` and `released` date change only when this agent does.
