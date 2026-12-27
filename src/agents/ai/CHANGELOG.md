# ai changelog

## 1.0.16

Starts on demand: runs only while a message waits or it has work. A session's token goes to its own bus alone, also from a client library.

## 1.0.15

Shared code changed; nothing is different in use.

## 1.0.14

Accepts the bus's new `relayed` field in a request; nothing else changes.

## 1.0.13

Updated together with bus 1.1.26; answers and commands are unchanged.

## 1.0.12

Reads a bigfile only when the daemon admits the caller too.

## 1.0.11

An instance with Configuration region serves Amazon Bedrock (ask, models, model, embed, image) with AWS keys from its Secret or the runner env file; ask takes an optional --model.

## 1.0.10

ask takes files (PNG, JPEG, PDF, WAV) by bigfile reference, read under the caller's rights.

## 1.0.9

Ships the client that checks its own-realm name through the daemon.

## 1.0.8

Declares its extra asks in agent.json; callers send it only those.

## 1.0.7

Batch results are kept per job in the agent's own storage, served only to the job's caller through batch-get, and removed a week after the job ends.

## 1.0.6

Adds batch and batch-get: prompt batches over the OpenRouter batch API with item and cost caps; unfinished items are logged and dropped.

## 1.0.5

Agent help omits an empty version.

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
