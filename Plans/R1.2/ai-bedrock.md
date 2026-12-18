# AI agent on Bedrock

📌 **TL;DR:** Built 2026-12-18; the current contract is [the AI guide](../../docs/agents/ai.md#amazon-bedrock). An `#ai` instance can serve Amazon Bedrock instead of OpenRouter, with the same commands. The instance's Configuration picks the backend; callers see no difference except refusals for what Bedrock lacks. `ask` gets an optional model in every form. `#bedrock` stays, marked legacy.

## The idea

Owner, 2026-12-18: "backend at the instance level; it works out what it needs from the config keys"; "ask should support an optional model too"; "#bedrock stays — we say it is legacy — Max still uses it".

| Rule | |
|---|---|
| One backend per instance | For example `#ai/bedrock`; nothing per call, no model prefixes |
| Picked by Configuration keys | `region` means Bedrock; otherwise OpenRouter (or `base_url`'s OpenAI-compatible API). `region` and `base_url` together are a configuration error, refused loudly |
| Same commands | `ask`, `models`, `model`, `embed`, `image` keep their names, forms and answers. A text `ask` still answers text with tokens and cost; a chat JSON `ask` still answers an OpenAI-shaped response |
| Missing on Bedrock | `decide`, `balance` and `key` are refused by name. `batch` is refused at first (Bedrock batch needs S3) |
| Optional model on `ask` | Text form `ask --model=<id> <prompt>`, as well as `model` inside a chat JSON request; the configured `model` remains the default. Applies to both backends |
| `#bedrock` | Stays deployed and unchanged; its doc says it is legacy (owner, 2026-12-18: "just mention it in docs") |

## Method mapping

| Method | Bedrock |
|---|---|
| `ask` | Converse API; chat JSON is translated to Converse and the reply back to the OpenAI shape; bigfile attachments as today |
| `models`, `model` | Foundation model and inference profile listings for the region |
| `embed` | Bedrock embedding models (Titan, Cohere) |
| `image` | Bedrock image models, into `#ai`'s own bigfile record as today |

## Decided

Owner, 2026-12-18 ([№Q476–Q478](resolved.md#Q476)):

| Topic | Decision |
|---|---|
| Cost | A price table in the instance Configuration, USD per million input and output tokens per model; a model missing from it, or no table, gives no cost field |
| AWS keys | Both homes: the record's Secret, or the runner's env file for the agent; one instance uses one of them |
| Model IDs | Bedrock's own IDs and inference profiles (`us.anthropic.…`), as `models` lists them; no mapping from OpenRouter names |
