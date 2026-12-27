# dbsync changelog

## 1.0.14

A session's token goes to its own bus alone, also from a client library.

## 1.0.13

A request is carried out even when its sender can't be told, and the log says so. A request that got no answer may have been carried out: check before you send it again.

## 1.0.12

Restarts after losing the bus, including a lost type lookup at startup; a configuration error still stops it.

## 1.0.11

The bundled bus client can name who a bigfile read is for; no change in what this agent does.

## 1.0.10

Help and examples name the agent bare, as the bus does since SN1.

## 1.0.9

Ships the client that checks its own-realm name through the daemon.

## 1.0.8

Declares its extra asks in agent.json; callers send it only those.

## 1.0.7

Ships the client update that exposes reader counts without changing send.

## 1.0.6

Ships the shared FileScan confirmation, settle and name handling updates. Agent help omits an empty version.

## 1.0.5

Internal only: the delivery code it shares with filescan changed; dbsync behaves as before.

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
