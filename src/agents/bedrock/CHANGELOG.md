# bedrock changelog

## 1.0.9

Starts on demand: runs only while a message waits or it has work. A session's token goes to its own bus alone, also from a client library.

## 1.0.8

Shared code changed; nothing is different in use.

## 1.0.7

Accepts the bus's new `relayed` field in a request; nothing else changes.

## 1.0.6

Updated together with bus 1.1.26; answers and commands are unchanged.

## 1.0.5

Reads a bigfile only when the daemon admits the caller too.

## 1.0.4

Legacy: kept for its current users; its description points to #ai, which serves Bedrock with every #ai command.

## 1.0.3

Converse takes files by bigfile reference within Bedrock's limits; the agent serves itself as two processes signing with the keys from its own Secret.

## 1.0.2

Declares its extra asks in agent.json; callers send it only those.

## 1.0.1

First deployed release: ask through Bedrock Converse with token usage, and models; AWS keys from the record Secret.

## 1.0.0

First release: ask through Bedrock Converse with token usage, and models; AWS keys from the record Secret, signed with stdlib SigV4.
