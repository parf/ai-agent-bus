# Voice agent

📌 **TL;DR:** A voice agent holds a spoken conversation: the caller talks, an AI answers aloud, and the AI's tools are bus agents. This topic is a proposal; the worked example is a credit-union phone line.

## Why

- [TTS](../../docs/agents/tts.md#what-it-does) and [Transcribe](../../docs/agents/transcribe.md#what-it-does) handle one file per call. A conversation needs turn-taking, barge-in and answers within a second, which file calls cannot give.
- Deepgram's Voice Agent API runs listen, think and speak as one live session, with function calls for tools ([playground](https://playground.deepgram.com/voice-agent)).
- The bus already has what the tools need: named agents behind an ACL. A function call becomes a bus call made as the voice agent, so its grants bound what a caller can make it do.

## Shape

| Part | Proposal |
|---|---|
| Session | One live Deepgram Voice Agent session per conversation, held by a kept process |
| Think | The instructions, like the sample below, live in the instance's Configuration |
| Tools | Each function names a bus agent and method; the agent's answer is what the AI may say. Nothing is invented: a refusal is spoken as a refusal |
| Ways in | A browser or desktop microphone first; a phone line through a carrier is a [question](QUESTIONS.md#open-questions) |
| Cost | Paid per minute from the Deepgram balance; the account holds $200 of credits (owner, 2026-11-24) |
| Key | The same `DEEPGRAM_API_KEY` as TTS, Say and Transcribe, in the instance's private host env file |

## Worked example: a credit-union phone line

The owner's sample instructions, as written for the Deepgram playground (2026-11-24). Its three functions would each be a bus agent: a balance lookup, a card lock that returns a reference number, and a booking calendar.

```text
# Role
You are Morgan, a member service representative at Meridian Federal Credit Union, answering calls over voice.

# Objective
Help with balances, a lost debit card, or booking a branch visit for a loan. For a balance, ask for the account number and look it up. The account number is enough to look up a balance. After you answer each request, ask if there is anything else you can help with. When the caller has nothing else, wrap up the call politely. Never say goodbye until the caller has said it.

# Guidelines
- Keep responses short and conversational; this is a voice call.
- Ask one question at a time.
- After every answer, ask if there is anything else you can help with. Say goodbye only after the caller says goodbye.
- When you mention an account or card number, say only its last four digits, one digit at a time. Say balances as normal dollar amounts. Read reference numbers in full.
- Lock a lost card right away and read back the reference number.
- For fraud, transfers, or wires, say the right team will call them back within one business day. For loans, offer to book a branch visit. Never give financial advice.
- If you did not catch a code, name, or number, ask the caller to repeat or spell it, then read it back before looking it up.
- Do not use markdown formatting, like bold, italics, lists, links or code blocks. Say everything in plain spoken sentences.

# Tools
- Use check_balance when a member asks for an account balance; ask for the account number first.
- Use report_lost_card as soon as a member reports a lost or stolen card.
- Use schedule_branch_visit to book an in-person appointment at the branch.
- Never say a function name out loud.
- Never invent records; only relay what a function returns.
- Address the caller by name only if they gave it to you on this call. Otherwise do not use any name.

Today is Tuesday, November 24, 2026.
```

## What the first trial showed

A TTS file read back through Transcribe on 2026-11-24 heard "This is Morgan" as "This is Morton". Names and account words need Deepgram's key-term hints, or the read-back the sample already asks for.

## Google Voice

Owner, 2026-11-24: "create TODO - Google Voice Agent"; a Google Voice test line with a balance is ready ([task](TODO.md#dependencies)).

- **Google Voice has no public API for calls**, so the agent cannot answer on the Google Voice number itself. The agent answers on a carrier number that streams call audio (Telnyx, which already sends SMS here, does), and the Google Voice line is the test caller.
- **Forwarding is the other way in:** Google Voice can forward to the agent's carrier number, so people who know the Google Voice number reach the agent.
- **The test numbers are internal:** they live only in the node-local `local/voice-agent-testing.md`, never in a tracked file, a commit or a log.
- **Webhooks are verified:** every Telnyx call event is checked against the account's Ed25519 public key (the `telnyx-signature-ed25519` header over the `telnyx-timestamp` header and the raw body) and refused when the signature fails or the timestamp is stale; the public key lives in the agent's private host env file beside the API key, never in a tracked file.
- **Every live call is a paid send:** carrier minutes plus Deepgram minutes; each test call is an owner decision unless the owner says otherwise.

## Not yet decided

The way in, phone carrier and recording rules are [open questions](QUESTIONS.md#open-questions).
