# voyage changelog

## 1.0.11

Starts on demand: runs only while a message waits or it has work. A session's token goes to its own bus alone, also from a client library.

## 1.0.10

Shared code changed; nothing is different in use.

## 1.0.9

The bundled bus client can name who a bigfile read is for; no change in what this agent does.

## 1.0.8

Ships the client that checks its own-realm name through the daemon.

## 1.0.7

Serves the bulk upsert batch path; declares its extra asks.

## 1.0.6

Batch results are kept per job in the agent's own storage, served only to the job's caller through batch-get, and removed a week after the job ends.

## 1.0.5

Adds batch-embed, batch-get and batch-cancel over the Voyage batch API; runs as two kept processes so live embeds never wait.

## 1.0.4

A body starting with "{" stays a JSON request; a failed decode answers invalid_request with an "embed <text>" hint.

## 1.0.3

Agent help omits an empty version.

## 1.0.2

A new picture in its own vivid colors.

## 1.0.1

Ships its picture, `agent.webp`: help names it with its hash, the `image` ask returns it, and the web shows it on the agent page and in lists.

## 1.0.0

First version of its own. Until 2026-11-07 this agent reported the shared agent-pack version (last 1.0.5); from now its `version` and `released` date change only when this agent does.
