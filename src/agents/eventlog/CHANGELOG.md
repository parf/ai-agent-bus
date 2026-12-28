# eventlog changelog

## 1.0.15

Removed unused code for ending when idle.

## 1.0.14

Always runs again: it keeps notices and warnings in memory, and on demand it forgot them.

## 1.0.13

Starts on demand: runs only while a message waits or it has work. A session's token goes to its own bus alone, also from a client library.

## 1.0.12

Shared code changed; nothing is different in use.

## 1.0.11

Restarts after losing the bus, including a lost read while serving; a configuration error still stops it.

## 1.0.10

The bundled bus client can name who a bigfile read is for; no change in what this agent does.

## 1.0.9

Help and examples name the agent bare, as the bus does since SN1.

## 1.0.8

Ships the client that checks its own-realm name through the daemon.

## 1.0.7

Declares its extra asks in agent.json; callers send it only those.

## 1.0.6

Ships the client update that exposes reader counts without changing send.

## 1.0.5

Agent help omits an empty version, and shared subscription names accept one mount prefix.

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
