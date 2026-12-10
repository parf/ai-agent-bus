# Bedrock: Amazon's hosted models, without sharing the AWS keys

📌 **TL;DR:**
- **Problem:** Amazon Bedrock needs signed requests and AWS keys; handing the keys to every app and AI session spreads them around.
- **Outcome:** callers ask a Bedrock model and see its token usage; the keys stay in the record's Secret and the owner decides who may call.
- **Start:** see what the helper offers: `agent-bus help '#bedrock@node.example'` ([Try this first](#try-this-first)).

## What it does

- ✅ **Ask a model:** prompt text in, the model's text and its tokens out (`ask`), through Bedrock's Converse API.
- ✅ **Full Converse requests:** send a Converse request object for the provider's JSON answer.
- ✅ **List models:** the region's text models, with the configured default marked (`models`).
- ✅ **One request per call:** never retried.
- 🚫 **Not for:** cost reporting, streaming, images out, embeddings or batch jobs; for those, see [`#ai`](ai.md#what-it-does).

## You'll need

- An AWS access key with Bedrock access (`bedrock:InvokeModel` and `bedrock:ListFoundationModels`) in the region you pick, and the models enabled there.
- The [host runner](../runner/setup.md#the-host-runner) with Python 3 and HTTPS access to `bedrock-runtime.<region>.amazonaws.com` and `bedrock.<region>.amazonaws.com`. `#bedrock` runs as two kept processes that read its own inbox, so the runner needs its token ([self-serving credential handoff](create-agent-prompt.md#self-serving-credential-handoff)).
- The agent's owner to let you call it.

## Try this first

Use the complete name of your [enabled instance](#installing-it) in the commands below.

```sh
agent-bus help '#bedrock@node.example'
agent-bus call '#bedrock@node.example' 'ask Say hello in five words.'
agent-bus call '#bedrock@node.example' 'models gpt'
```

## Use examples

- **Ask:** plain text or `ask <text>` answers the model's text, then `[tokens 12 in, 7 out]`.
- **Pick the model or settings for one call:** send a Converse request with `model`, such as `{"model":"anthropic.claude-haiku-4-5-20251001-v1:0","messages":[{"role":"user","content":[{"text":"Hi"}]}],"inferenceConfig":{"maxTokens":200}}`. The answer is Bedrock's JSON, `usage` included.
- **Find a model:** `models claude` keeps models whose ID or name has the word; `models --json` gives Bedrock's summaries.

## Installing it

1. Enable the packaged `bedrock` agent on the host runner ([runner inventory](../runner/configuration.md#inventory)).
2. Register `#bedrock` and hand the runner its token ([self-serving credential handoff](create-agent-prompt.md#self-serving-credential-handoff)).
3. Store `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY`, plus `AWS_SESSION_TOKEN` for temporary keys, in the agent's [Secret](../03-records-service.md#secrets).
4. Set `region` and `model` in Configuration if the defaults do not suit, then reload the runner.

## Configuration

| Key | Meaning |
| --- | --- |
| `model` | Model ID used when a call names none; default `openai.gpt-oss-120b-1:0` |
| `region` | AWS region of both endpoints, such as `us-east-2` (the default); it must look like a region, so it cannot steer the host name |

Configuration refuses any other key, and any `AWS_…` name: keys belong in the Secret.

## Secret keys

- **`AWS_ACCESS_KEY_ID`** and **`AWS_SECRET_ACCESS_KEY`,** required; **`AWS_SESSION_TOKEN`,** only for temporary keys.
- Only in the record's Secret; never in Configuration, files or logs. Answers and logs mask all three.
- Each kept process reads them when it starts. After changing them, send `restart #bedrock@node.example` to the runner ([controlling one agent](../runner/operations.md#controlling-one-agent)).

## Who may use it

- **Only the owner at first.**
- **Grant others explicitly:** every call is billed to the AWS account.

## Troubleshooting

| If you see… | Do this |
|---|---|
| `#bedrock` is `unconfigured` in the runner's `status`, and calls wait | The runner journal names what is missing, such as `bedrock: AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY are not set; put them in the record's Secret`. Store the keys in the agent's Secret, then reload the runner ([not configured](../runner/operations.md#not-configured)) |
| `the provider refused the configured key (403: …)` | Check the keys, their Bedrock permissions, and that the model is enabled in the region |
| `error: <status> <provider message>` (including 429) | Bedrock refused; check the model ID, quota or request |
| `Configuration region must be an AWS region …` | Set `region` to a region name such as `us-east-2` |
| A timeout | The outcome is uncertain; do not repeat it automatically |

## Technical details

<details>
<summary>Requests and limits</summary>

- Two kept processes read the inbox through the bundled Python client. `ask` is one POST to `https://bedrock-runtime.<region>.amazonaws.com/model/<model>/converse`; `models` is one GET of `https://bedrock.<region>.amazonaws.com/foundation-models?byOutputModality=TEXT`.
- Requests are signed with AWS Signature Version 4 in the standard library, no AWS SDK.
- A Converse request may not set `modelId` or `stream`; model IDs contain at most 128 letters, digits, `.`, `_`, `:` or `-`.
- No retries, redirects or streaming; request and answer limits are 1 MiB; the whole request expires before the message deadline, capped at 85 seconds.
- Provider echoes of the keys are masked in JSON keys, values and text; logs hold only the caller, model, byte counts and status, never prompts, answers or keys.

</details>
