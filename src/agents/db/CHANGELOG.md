# db changelog

## 1.0.8

For macOS the package is made for Apple silicon only.

## 1.0.7

Its test fixtures take the gate lock under the bare name smoke-gate; nothing changes for callers.

## 1.0.6

Declares its extra asks in agent.json; callers send it only those.

## 1.0.5

Test database runs on tmpfs; no behaviour change.

## 1.0.4

The database proxy ships as a bundled agent with its pinned drivers, their licenses and a NOTICE, and has its own user page.

## 1.0.3

Agent help omits an empty version.

## 1.0.2

A new picture in its own vivid colors.

## 1.0.1

Ships its picture, `agent.webp`: help names it with its hash, the `image` ask returns it, and the web shows it on the agent page and in lists.

## 1.0.0

First version of its own. Until 2026-11-07 this agent reported the shared agent-pack version (last 1.0.5); from now its `version` and `released` date change only when this agent does.
