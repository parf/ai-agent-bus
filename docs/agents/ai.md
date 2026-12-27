# AI: ask a language model without sharing its password

📌 **TL;DR:**
- **Problem:** scripts and AI sessions need model access without each holding the account key.
- **Outcome:** everyone on the bus asks one shared door and gets the answer; the key stays on the server and the administrator decides who may ask.
- **Start:** see what the helper offers: `agent-bus help '#ai@node.example'` ([Try this first](#try-this-first)).

## What it does

- ✅ **Ask:** send a question or a full chat request, get the answer text or the provider's full reply (`ask`, or just your text). A text answer ends with its tokens and cost. `ask --model=<id>` picks a model for one question.
- ✅ **Decide:** send a question with fixed choices, get each choice with its probability (`decide`, see [typed decisions](#typed-decisions)).
- ✅ **Embed:** send a JSON text or list of texts, get one vector per text (`embed`, see [embeddings](#embeddings)).
- ✅ **Models:** list the provider's models as a table of context length, price per million tokens and input kinds, with your default marked (`models`; `models --images` gives image models and their input kinds, and `model <id>` their price per image-output token), or see one model's context length, prices and input kinds for each provider that serves it (`model <id>`; for an image model, its parameters and prices).
- ✅ **Account:** see the remaining credit (`balance`) or the key's spend limit, remaining credit and rate limit, never the key itself (`key`). Only the Owner and Maintainers may ask.
- ✅ **Same as the provider:** every method goes to the configured provider and answers what it says. A provider without one of these methods gets `provider has no <method>`.
- ✅ **Files:** ask about a PDF, a PNG or JPEG picture or a WAV recording past the 1 MiB message limit: put it in a bigfile on your own record and name it in the request (see [files](#files)).
- ✅ **Images:** make pictures from a prompt (`image`, see [images](#images)). Each picture goes into `#ai`'s own bigfile record for 24 hours, and the answer names it. Only the Owner and Maintainers may ask.
- ✅ **Batches:** run one prompt over many items at about half price, answers usually within 24 hours (`batch`, see [batch jobs](#batch-jobs)).
- ✅ **Amazon Bedrock:** an instance with a `region` serves Bedrock's models with the same commands (see [Bedrock](#amazon-bedrock)).
- 🚫 **Not for:** long conversations with memory (each call stands alone: send the context again), live word-by-word output (no streaming), or text that must never reach an outside AI provider (the provider sees every prompt).

## Typed decisions

- **What:** `decide` asks a decision model, such as Jev, a question with fixed answers and returns how likely each answer is.
- **Provider:** it uses the [OpenRouter Decisions API](https://openrouter.ai/docs/api/api-reference/alphadecisions/submit-a-decisions-request).

```sh
agent-bus call '#ai@node.example' 'decide {"model":"typesafe/jev-1.14","state":"Tea","questions":{"drink":{"type":"choice","instructions":"Which drink?","criteria":{"tea":"Tea","coffee":"Coffee"}}}}'
```

## Embeddings

- **What:** `embed` sends texts to the provider's `/embeddings` and answers `{"model":...,"vectors":[[...],...]}`, one vector per text, in order.
- **Form:** `embed "one text"`, `embed ["first","second"]` or `embed {"input":[...],"model":"..."}`. Other text after `embed` is an ordinary prompt.
- **Model:** set `embed_model` in Configuration, or put `"model"` in the request object.
- **Size:** one answer, with its reply envelope, holds at most 1 MiB, so a large batch is refused as `N items × D dims > max M`. Split it and send again.
- **Cost:** the agent learns a model's vector size from its first answer. So the first over-limit request to a new model costs one provider call; later ones are refused before any call.

```sh
agent-bus call '#ai@node.example' 'embed ["first text","second text"]'
```

## Files

- **What:** in a chat request, a part may name a [bigfile](../03-records-kv.md#bigfiles) where it would carry a file's bytes. `#ai` reads the file and sends its bytes in the provider's own form; your message stays under 1 MiB.
- **Where:** an `image_url` part takes PNG or JPEG, a `file` part PDF, an `input_audio` part WAV. The type is what the file's bytes show, never what the request says.
- **Whose:** any bigfile that you and `#ai` may both [read](../03-records-kv.md#bigfiles): on your own record, admit `#ai` to its allow list. When either may not read it, the answer is `bigfile_forbidden` and that file is not downloaded.
- **Reference:** exactly `record`, `name`, `size` and `sha256`, as `bigfile put` printed them; a file that is no longer that version is refused.
- **Model:** an image or audio part needs a model whose catalogue entry lists that input; the provider reads a PDF for any model.

```sh
agent-bus bigfile put '#me@node.example' order.pdf ./order.pdf --ttl=1h
agent-bus call --wait=90s '#ai@node.example' '{"messages":[{"role":"user","content":[{"type":"text","text":"What does this order require?"},{"type":"file","file":{"filename":"order.pdf","bigfile":{"record":"#me@node.example","name":"order.pdf","size":48213,"sha256":"<sha256 the put printed>"}}}]}]}'
```

## Images

- **What:** `image` sends a prompt to the provider's image API and puts every picture it returns into `#ai`'s own [bigfile](../03-records-kv.md#bigfiles) record, kept 24 hours.
- **Form:** a JSON object only: `image {"prompt":"a red panda","n":2}`. Other text after `image` is an ordinary prompt.
- **Wait:** use `agent-bus call --wait=90s '#ai@node.example' 'image {"prompt":"a red panda"}'`. A call leaving less than 30 seconds for generation is refused before the paid request: `image needs at least 30 s for generation: use --wait=60s or more (90s recommended)`.
- **Model:** set `image_model` in Configuration, or put `"model"` in the request. With neither, the answer is `no image model configured` and nothing is sent: `#ai` never picks a paid model for you.
- **Answer:** one line per picture with its bigfile name, type and size, then the cost:

```text
#ai@node.example/image-3f9c0a1b2c3d4e5f.png image/png 1234567 bytes, kept 24 h

[tokens 0 in, 4175 out; cost 0.04 USD]
```

- **Download:** `agent-bus bigfile get '#ai@node.example' image-3f9c0a1b2c3d4e5f.png -o panda.png`. The Owner, Maintainers and whoever the record's allowed list admits may read it.
- **Room:** the record holds at most 100 pictures and 256 MiB. A request that might not fit, counting 32 MiB for each picture asked for, is refused before the paid call: `#ai@node.example bigfile record is full (...)`. Wait for older pictures to expire.

## Batch jobs

- **What:** `batch` sends one prompt over a list of items to OpenRouter's [batch API](https://openrouter.ai/docs/guides/features/batch-api) as one provider batch, at about half the usual price. Most batches finish in minutes; the provider allows up to 24 hours on most providers and up to 96 hours on Google Vertex.
- **Form:** `batch {"prompt":"Classify the review.","items":["first","second"]}`, with an optional `model` (one with a batch variant) and `max_tokens` (default 1024). The answer comes at once: the job's first state, `{"job":"batch-…","seq":1,"state":"running",…}`. A refusal before the submit is an `error:` answer instead.
- **Progress:** each later change of state comes to the caller's route as a message: the job, an increasing `seq`, the state (`running`, `done`, `failed`, `unknown` or `interrupted`), the provider's status and the items done, failed and waiting. Keep only the highest `seq`. After a reconnect, `batch-get {"job":"batch-…"}` answers the latest state; no new batch is sent.
- **Result:** when the job ends, every item's outcome, in your order, is kept for 7 days in result pages only you can read. The final state gives `pages`; `batch-get {"job":"batch-…","page":1}` answers the state plus that page's `results`, up to `pages`. An answer too large for one page (384 KiB) fails that item alone. After 7 days the state says `expired` and the pages are gone.
- **Unfinished items:** if the batch expires or the provider cancels it, items without a result are dropped and the log names each. Nothing is sent again: a resend could pay twice. Start a new job for them.
- **No cancel:** `#ai` has no method to stop a batch. OpenRouter can stop only OpenAI and Google Vertex batches, and only for organizations that have it enabled; elsewhere a batch runs, and bills, to the end.
- **Limits:** `batch_max_items` and `batch_max_usd` must be set. A job over `batch_max_items` is refused before any provider call; one over `batch_max_usd` is refused after the free price lookup and before the submit. The cost is estimated at list price: four characters a token in, plus every item's whole `max_tokens` out.
- **Privacy:** the provider keeps the texts for 30 days, runs batches on US infrastructure and allows no Zero Data Retention.
- **Who:** anyone on the allowed list may start a job; only that caller can read it.

```sh
agent-bus call '#ai@node.example' 'batch {"prompt":"Answer yes or no: is this review positive?","items":["Great tea","Cold and late"]}'
agent-bus call '#ai@node.example' 'batch-get {"job":"batch-3f9c0a1b2c3d4e5f"}'
```

## Amazon Bedrock

Set `region` in an instance's Configuration, for example `#ai/bedrock`, and it serves Amazon Bedrock instead of OpenRouter. Callers send the same calls and get the same answer shapes.

| Call | On Bedrock |
|---|---|
| `ask` | Bedrock's Converse API. A text answer ends with its tokens, plus its cost when `prices` lists the model. A chat request takes `messages` (`system`, `user`, `assistant`) whose content is text or a list of parts: `text`, `image_url` (PNG, JPEG, GIF or WebP, up to 3.75 MB), `file` (PDF, up to 4.5 MB) and `input_audio` (WAV), each as a base64 data URL or a [bigfile](#files), never a link; files go only in a user message. It also takes `max_tokens`, `max_completion_tokens`, `temperature`, `top_p` and `stop`; any other field is refused by name. The answer is in the chat-completions shape |
| `models`, `model <id>` | The region's foundation models and system inference profiles, with prices from `prices`; `model` reads a model or else an inference profile |
| `embed` | Amazon Titan text models, up to 32 texts, or Cohere models, up to 96, embedded as documents; the answer is the same model and vectors |
| `image` | Amazon Nova Canvas or Titan Image models make up to 4 images a call; Stability models one, with `aspect_ratio` and `output_format`. A request takes `prompt`, `model`, `n` and `seed`; any other field is refused by name. Pictures are kept as on OpenRouter, without a cost line |
| `decide`, `balance`, `key`, `batch` | Refused by name |

- **Model IDs** are Bedrock's own, as `models` lists them: `amazon.nova-pro-v1:0`, or an inference profile such as `us.anthropic.…`. Some models answer only through a profile: Cohere Embed v4 is `us.cohere.embed-v4:0`.
- **AWS keys:** `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY` and, for temporary keys, `AWS_SESSION_TOKEN`, either in the record's Secret or in the runner's host environment file. Keys in both are refused, and the process exits 78 naming what is missing; it never needs `OPENROUTER_API_KEY`.
- **Example:** `agent-bus config '#ai/bedrock@node.example' '{"region":"us-east-2","model":"us.anthropic.claude-haiku-5-5-v1:0","prices":{"us.anthropic.claude-haiku-5-5-v1:0":{"input":1,"output":5}}}'`

## You'll need

- An account with an AI provider that speaks the common OpenAI format, such as OpenRouter: its key and a model name.
- A bus runner with Python 3 and network access. `#ai` runs as two processes that read its own inbox, [started on demand](../runner/configuration.md#start-on-demand), so the runner needs its token ([self-serving credential handoff](create-agent-prompt.md#self-serving-credential-handoff)).

## Try this first

Use the complete name of your [enabled instance](#installing-it) in the commands below.

- See what the helper does, its settings and the key's name (never the key):

```sh
agent-bus help '#ai@node.example'
```

<details>
<summary>More help forms</summary>

- `agent-bus help '#ai@node.example' config` and `... secret` show one part.
- Scripts can use `call ... --help-config`, `--help-secret` or `--help-json`.

</details>

## Use examples

- **Ask one question:** `agent-bus call '#ai@node.example' --wait=60s 'Explain a database backup in one sentence.'`
- **Send a full chat request:** `agent-bus call '#ai@node.example' --wait=60s '{"messages":[{"role":"user","content":"Say hello in French."}],"temperature":0.2}'`
- **Use another model once:** add `"model":"openai/gpt-4.1-mini"` to the JSON.
- **Pick a model:** `agent-bus call '#ai@node.example' 'models claude'` (or `models free`), then `agent-bus call '#ai@node.example' 'model openai/gpt-4.1-mini'` for its prices per provider.
- **Which model for what:** [OpenRouter's models, Nov 5 2026](supplemental/OpenRouterModels-Nov-5.md#which-to-use) groups every model by kind and vendor, says what each is for, and puts each vendor's strongest current one first.
- **Find an image model:** `agent-bus call '#ai@node.example' 'models --images'`, then `model <id>` for its parameters and prices.
- **Embed texts:** `agent-bus call '#ai@node.example' 'embed ["first text","second text"]'`.
- **Check the account:** `agent-bus call '#ai@node.example' balance` or `... key` (Owner and Maintainers).
- **Get probabilities for fixed choices:** a `decide` call, [above](#typed-decisions).
- **Ask from my AI session:** say "Ask the AI helper to explain this error."

## Installing it

1. Use the AI package included with the bus installation.
2. Put `OPENROUTER_API_KEY` in the instance's private [host environment file](../runner/configuration.md#environment-files), owned by the runner account with mode 0600. Without it each process exits 78 and logs `OPENROUTER_API_KEY is not set`.
3. Hand the runner `#ai`'s token, as in [self-serving credential handoff](create-agent-prompt.md#self-serving-credential-handoff).
4. Set `enabled:true` for `ai` in the [runner inventory](../runner/configuration.md#inventory), preserving other entries, then reload the runner.
5. Set the default model: `agent-bus config '#ai@node.example' '{"model":"openai/gpt-4.1-mini"}'`. A Configuration change restarts the processes, each after the message it is answering.
6. Grant access only to callers who may spend the provider balance.

## Configuration

- `model` is the default chat model when a call names none, for example `openai/gpt-4.1-mini`; it is not used by `decide`. `models` marks it.
- `embed_model` is the default embedding model for `embed`, for example `openai/text-embedding-3-small`.
- `image_model` is the default image model, for example `openai/gpt-image-2`; `models --images` marks it. Without it, `image` needs a `model` in each request.
- `base_url` is the OpenAI-compatible API root; default: `https://openrouter.ai/api/v1`. Only a trusted administrator should change it: it receives the provider key. Redirects are not followed.
- `batch_max_items` and `batch_max_usd` cap one batch job's items and estimated cost; `batch` is refused until both are set.
- `batch_poll` is the seconds between polls of running batch jobs, at least 5; default: 60.
- `region` makes the instance serve [Amazon Bedrock](#amazon-bedrock); it cannot be set with `base_url` or the batch keys.
- `prices`, on Bedrock only, maps model IDs to USD per million `input` and `output` tokens, for each answer's cost.

## Secret keys

- **`OPENROUTER_API_KEY`,** only in the runner's private host file; not needed on a Bedrock instance.
- **AWS keys** on a [Bedrock instance](#amazon-bedrock): in the record's Secret or the runner's private host file, never both.
- **Never** in Configuration, bus Secret, a call body or a command argument.

## Who may use it

- **Only callers on the agent's allowed list;** it alone decides who spends the provider balance.
- **`balance`, `key` and `image` are for the Owner and Maintainers only.** Anyone else gets `<method> needs the owner or maintainer role`, and no provider call is made. The roles are the ones the daemon puts on the message; a sender cannot add one.
- **Every picture is readable by every allowed caller.** The bigfile record is `#ai`'s own, so anyone on its allowed list can list and download all its pictures until they expire; do not put a private prompt's picture there.
- **A batch job and its results are readable only by the caller who started it,** through `batch-get`; they are in no bigfile.
- **No other roles or per-caller limits.**
- **The provider sees each prompt** and may keep it under its own policy.

<details>
<summary>Narrowing access and limits</summary>

The list is stored by the daemon and survives a runner reload. To narrow an existing `*` grant to the owner and their agents:

```sh
agent-bus manage '#ai@node.example' --add-to-set-allow '@owner'
agent-bus manage '#ai@node.example' --remove-allow '*'
```

- The caller's wait bounds a request, up to the package's 60-second timeout.
- Requests and answers are at most 1 MiB each.

</details>

## Troubleshooting

| If you see… | Do this |
|---|---|
| `needs OPENROUTER_API_KEY`, or `OPENROUTER_API_KEY is not set` when run directly | Ask the host administrator to set the host file, then reload |
| `the provider refused the configured key (401: …)` or `(403: …)` | Ask the administrator to check `OPENROUTER_API_KEY` and the provider account |
| `the provider refused for lack of credit (402: …)` | Ask the administrator to add credit |
| A bus permission refusal | Ask the owner to add you to the allowed list |
| `set Configuration model or provide a request model` | Set a default model or put `model` in the JSON; no provider call happens until then |
| Invalid request or Configuration | Check the model, API root and JSON; do not request streaming |
| Provider request timed out | Shorten the request or wait longer, at most 60 seconds |
| Answer exceeds the size bound | Ask the model for a shorter answer |
| `provider has no <method>` | The configured provider lacks that method; use OpenRouter, or skip it |
| `N items × D dims > max M` | Send at most M texts per `embed` call |
| `balance needs the owner or maintainer role` | Ask the Owner; only the Owner and Maintainers see the account |
| `no image model configured` | Set `image_model` in Configuration or put `model` in the `image` request |
| `bigfile record is full` | Wait for older pictures to expire (24 hours), or delete some with `agent-bus bigfile rm` |
| `batch needs Configuration batch_max_items and batch_max_usd` | Ask the administrator to set both caps |
| `batch of N items is over batch_max_items M` or `batch estimate … is over batch_max_usd` | Split the items into smaller jobs; nothing was sent |
| `400 …` from `batch` | The model has no batch variant; pick one that has |
| `no batch job … of yours` | Check the job name; only the caller who started a job can read it |
| A job ends `unknown` | `#ai` restarted while sending it, or the provider answered the submit with a server error, so the batch may run and bill; it is not sent again |
| A job ends `interrupted` | The provider no longer has the batch; start a new job |
| `cannot store images (<status>: ...)` | The bigfile store refused or is unavailable; see the daemon's bigfile status |
| `bigfile_forbidden: the caller and this agent must both be able to read …` | Put the file on your own record and add `#ai` to its allow list, or ask that record's Owner to admit you both |
| `bigfile_forbidden: a relayed request can't name a bigfile; …` | Send the request to `#ai` directly, not through a webhook or a mount |
| `bigfile read refused (400)` | The daemon cannot check your right to the file: ask the administrator to upgrade it |
| `bigfile_unavailable` or `bigfile_mismatch` | Put the file again and send the `size` and `sha256` that put printed |
| `too_many_files`, `file_too_large` or `files_too_large` | Send at most 5 files, each at most 25 MiB, 32 MiB together |
| `file_type` | PNG or JPEG in `image_url`, PDF in `file`, WAV in `input_audio`, to a model that takes that input |
| `deadline_too_short` | Wait longer, such as `--wait=90s` |

## Warnings and alerts

`#ai` [serves itself](README.md#agents-that-serve-themselves), so its web page shows only its starts, stops and exits. **Where** says where to find each of these.

| Where | When | What to do |
|---|---|---|
| page | `OPENROUTER_API_KEY` is missing, or Configuration is not JSON | Fix what the journal names, then reload the runner |
| journal | The provider refuses the key or the account (`"status": 401`, `402` or `403`) | Ask the administrator to check `OPENROUTER_API_KEY` and the provider account |
| journal | The provider cannot be reached (`"status": "unavailable"`) | Check the runner's network and `base_url` |
| journal | The provider rate-limits a call (`429`) or fails it (`5xx`) | Wait; if it repeats, check the provider's status and quota |
| journal | A provider call timed out (`"status": "timeout"`) | Shorten requests; repeated timeouts point at the provider |
| answer | A call names no model and Configuration has none | Set `model` in Configuration |

## Technical details

<details>
<summary>Request forms</summary>

- `ask` accepts a bare prompt, `ask <prompt>`, `{"method":"ask","prompt":"Hello"}`, `{"method":"ask","prompt":{"messages":[...]}}` or a chat-completions JSON object.
- The model is the Configuration `model` unless the call names one: `ask --model=<id> <prompt>` (only right after `ask`), `"model"` beside `"prompt"` in the JSON form, or `model` in a chat request. Two different model names in one call are refused.
- Prompt forms return assistant text; chat-body forms return the provider's JSON, including choices and usage.
- A JSON request may set `"model"` for that request only; streaming is not supported.
- A text answer ends with `[tokens <in> in, <out> out; cost <n> USD]` when the provider reports usage.
- `models [--images] [--json] [<word>]`, `balance` and `key` are the whole body; `models <word>` is always a filter, never a prompt: it keeps rows whose ID or name contains the word, or only free models for `free` (a price of exactly zero, or a `:free` ID); the image listing carries no prices, so `models --images free` is refused, and an image model's price is each endpoint's `pricing.image_output` in `model <id>`, USD per image-output token as the provider reports it, never converted to a price per image; a price the provider gives as NaN or infinite shows as `-`, and control characters in a cell are shown escaped; `--json` returns the provider's full records instead of the table, and the table's last line names the default (`default: unset`, or `(not listed)` when the listing lacks it); a configured variant such as `:nitro` marks its base model, and a canonical slug marks its model; `model <id>` takes one model ID; `embed` takes a JSON string, list or `{"input":...}` object, and `image` a JSON object; other text after any of them is a prompt. JSON forms: `{"method":"models","images":false,"json":false,"filter":"..."}` (each field optional), `{"method":"model","id":"..."}`, `{"method":"embed","input":...,"model":"..."}`.

</details>

<details>
<summary>Lookups and embeddings</summary>

- `models` reads `GET /models` (`--images`: `GET /images/models`), `model <id>` reads `GET /models/<id>/endpoints` and, when that is a 404, `GET /images/models/<id>/endpoints`, `balance` reads `GET /credits`, `key` reads `GET /key`, `embed` posts to `/embeddings` and `image` to `/images`, each under the configured `base_url`.
- A 401 or 403 from any method names the refused key, and a 402 the missing credit, with the provider's text masked.
- `image` is for the Owner and Maintainers. Like `decide`, only a JSON object is a request: `image {"prompt":"..."}` or `{"method":"image","prompt":"..."}`; "image recognition is…" stays an ordinary prompt for every caller. It takes a prompt, `model`, `n` from 1 to 4, `aspect_ratio`, `resolution`, `size`, `output_format` (png, jpeg, webp, svg or gif), `quality`, `background`, `seed`, and up to 16 `input_references` as https or `data:image/...;base64,` URLs, within 1 MiB. Each returned `b64_json` (or `data:image/...;base64,` URL) is decoded; its type is the provider's `media_type` or, without one, what its bytes show (PNG, JPEG, WebP, GIF or SVG); anything else is `provider returned no image`, with the call's cost. The provider's answer is read up to 48 MiB, accounting for both processes inside the runner's default 512M memory limit; a larger answer is refused after the call. Larger image workloads need a larger memory limit for `#ai`; the response cap still applies. The provider gets the call's alarm budget minus 15 seconds, leaving time to store the pictures and answer before stopping. Each picture is put as `image-<16 hex>.<ext>` with a 24-hour ttl. A picture over 32 MiB is named and not kept. The room check runs before the paid call and again with the real sizes; if another process fills the record in between, the answer names what was kept, the refusal and the cost.
- `model <id>` lists every endpoint with its own context length and prices; they are never merged.
- `key` answers only the limit fields; the provider's key label is dropped, since it repeats part of the key.
- `embed` allows at most floor((1048576 − O) / (25·D + 2)) texts for a D-dimension model. 1048576 bytes is the most the daemon reads of the reply request `#ai` sends back, sized here as the larger runner answer envelope. O is that envelope around an empty answer: the reply route, its topic and tag, and the body's escaping. Each number takes at most 24 characters plus a comma. A batch over the cap gets only the refusal, never a cut answer. Known vector sizes are kept in the agent's work directory, at most 256 models.
- `model <id>` takes `author/slug` or `author/slug:variant`; an empty, `.` or `..` part is refused before any call.

</details>

<details>
<summary>Files</summary>

- A request with files takes at most 5, each at most 25 MiB (26214400 bytes), checked from the references before any download.
- Its files together take at most 32 MiB (33554432 bytes): raw, base64 and the encoded request are about 3.7 copies of them, in one of the two processes sharing the runner's 512M memory limit.
- Before any download: the deadline must leave 30 seconds. Each download names the envelope's sender, never a name in the body, and the daemon must admit it too; a refused file ends the request before any paid call, though files before it were read.
- An image or audio part asks `GET /models/<id>/endpoints` first; a model it does not list that input for, or cannot look up, is refused before any paid call.
- Each part's bytes become a `data:` URL (`image_url.url`, `file.file_data`) or base64 with `format` `wav` (`input_audio.data`); a `file` part without a `filename` gets `file-<n>.pdf`, never the bigfile's name.
- The 1 MiB request bound counts everything but the files' bytes. The answer is read up to 16 MiB; a JSON answer over 1 MiB drops the provider's parsed-file annotations.

</details>

<details>
<summary><code>decide</code></summary>

- Only text after `decide ` that starts with `{` is a decision; "decide whether tea beats coffee" stays an ordinary prompt.
- The JSON method form is exactly `{"method":"decide","body":"<raw JSON string>"}`; a non-string `body` or extra method fields are refused.
- Put the decision model in the body; the chat default is never added, and a missing model is left to the provider to refuse.
- The raw string is validated as a non-streaming JSON object, then sent byte for byte, including whitespace and duplicate keys.
- The full provider JSON comes back, including every Choice probability; values are equal after JSON parsing, decimal spelling and arbitrary precision are not preserved, and non-standard NaN and Infinity are refused.
- `decide` uses the scheme, host and port of the trusted `base_url`, discards its path and posts to `/api/alpha/decisions`; `ask` appends `/chat/completions` to the configured base path.
- Every method spends the same key under the same ACL, with the same limits, deadline, masking, no-redirect and no-retry rules.
- Logs hold the caller, a bounded model ID (or `invalid`), byte sizes and status, never the request, response or key.

</details>
