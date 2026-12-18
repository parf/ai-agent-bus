# AI agent on Bedrock

📌 **TL;DR:** An `#ai` instance can serve Amazon Bedrock instead of OpenRouter, with the same commands. The instance's Configuration picks the backend; callers see no difference except refusals for what Bedrock lacks. `ask` gets an optional model in every form. `#bedrock` stays, marked legacy.

## The idea

Owner, 2026-12-18: "backend at the instance level; it works out what it needs from the config keys"; "ask should support an optional model too"; "#bedrock stays — we say it is legacy — Max still uses it".

| Rule | |
|---|---|
| One backend per instance | For example `#ai/bedrock`; nothing per call, no model prefixes |
| Picked by Configuration keys | `region` means Bedrock; otherwise OpenRouter (or `base_url`'s OpenAI-compatible API). `region` and `base_url` together are a configuration error, refused loudly |
| Same commands | `ask`, `models`, `model`, `embed`, `image` keep their names, forms and answers. A text `ask` still answers text with tokens and cost; a chat JSON `ask` still answers an OpenAI-shaped response |
| Missing on Bedrock | `decide`, `balance` and `key` are refused by name. `batch` is refused at first (Bedrock batch needs S3) |
| Optional model on `ask` | Text form `ask --model=<id> <prompt>`, as well as `model` inside a chat JSON request; the configured `model` remains the default. Applies to both backends |
| `#bedrock` | Stays deployed and unchanged; its doc says it is legacy and points to `#ai` on Bedrock, once that ships |

## Method mapping

| Method | Bedrock |
|---|---|
| `ask` | Converse API; chat JSON is translated to Converse and the reply back to the OpenAI shape; bigfile attachments as today |
| `models`, `model` | Foundation model and inference profile listings for the region |
| `embed` | Bedrock embedding models (Titan, Cohere) |
| `image` | Bedrock image models, into `#ai`'s own bigfile record as today |

## Not yet decided

- Cost per call: Bedrock reports tokens, not price ([Q476](QUESTIONS.md#ai-on-bedrock)).
- Where the AWS keys live ([Q477](QUESTIONS.md#ai-on-bedrock)).
- Model IDs: Bedrock's own or a mapping from OpenRouter names ([Q478](QUESTIONS.md#ai-on-bedrock)).
