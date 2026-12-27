# Voyage: meaning fingerprints for your texts

📌 **TL;DR:**
- **Problem:** finding texts by meaning, not exact words, needs an embedding service and a paid account key; handing the key to every app and AI session spreads it around and hides who spends the money.
- **Outcome:** callers get a "meaning fingerprint" for any text, and can re-order search results by relevance; the key stays on the server and the owner decides who may use it.
- **Start:** see what the helper offers: `agent-bus help '#voyage@node.example'` ([Try this first](#try-this-first)).

## What it does

- ✅ **Fingerprint a text:** numbers that put similar texts close together, called an embedding (`embed`).
- ✅ **Rerank:** put the best few results of a list first; any other Voyage request works the same way (`request`).
- ✅ **Search notes by meaning:** fingerprint each note, then the question, and compare.
- ✅ **Find duplicate tickets:** two matching texts give close fingerprints.
- ✅ **Power a RAG app:** [`#rag`](rag.md#what-it-does) calls it for every stored text.
- ✅ **Batches:** embed many texts at a third off, within 12 hours (`batch-embed`, see [batch jobs](#batch-jobs)).
- ✅ **One request per call:** `embed` and `request` send exactly one request to Voyage, never retried.
- 🚫 **Not for:** exact word or id lookups (a database is cheaper), or text that must never leave your servers (Voyage receives it).

## Batch jobs

- **What:** `batch-embed` sends many texts to Voyage's [batch API](https://docs.voyageai.com/docs/batch-inference) as one uploaded input file and one batch, a third off the usual price. Voyage finishes within 12 hours. The feature is in Voyage's Public Preview.
- **Form:** `batch-embed {"texts":["first","second"]}`, with an optional `input_type` (`query` or `document`) and `output_dimension` (256, 512, 1024 or 2048). It runs only the Configuration `model`, the one `batch_usd_per_mtok` prices; a request naming another model is refused. The answer comes at once: the job's first state, `{"job":"batch-…","seq":1,"state":"running",…}`. A refusal before anything is sent is an `error:` answer instead.
- **Progress:** each later change of state comes to the caller's route as a message: the job, an increasing `seq`, the state (`running`, `done`, `failed`, `unknown` or `interrupted`), Voyage's status and the texts done, failed and waiting. Keep only the highest `seq`. After a reconnect, `batch-get {"job":"batch-…"}` answers the latest state; nothing is sent again.
- **Result:** when the job ends, every text's vector, in your order, is kept for 7 days in result pages only you can read. The final state gives `pages`; `batch-get {"job":"batch-…","page":1}` answers the state plus that page's `results`, up to `pages`. After 7 days the state says `expired` and the pages are gone. A result file over 64 MiB, or pages over the store's limits, end the job `failed` with the reason.
- **Cancel:** `batch-cancel {"job":"batch-…"}` asks Voyage to stop. Texts already embedded are kept and billed; the rest are dropped.
- **Unfinished texts:** texts Voyage never ran, at expiry or after a cancel, are dropped and the log names each. Nothing is sent again: start a new job for them.
- **Limits:** `batch_max_items`, `batch_max_usd` and `batch_usd_per_mtok` must be set, and a job over a cap is refused before anything is sent. The cost is estimated at four characters a token at `batch_usd_per_mtok`, with no batch discount. One job's vectors must fit one 32 MiB result: about 1,300 texts at 1024 numbers each, more with a smaller `output_dimension`.
- **Privacy:** the input file and results stay at Voyage under the key's project.
- **Who:** anyone on the allowed list may start a job; only that caller can read its state and results, or cancel it.

```sh
agent-bus call '#voyage@node.example' 'batch-embed {"texts":["first note","second note"],"input_type":"document"}'
agent-bus call '#voyage@node.example' 'batch-get {"job":"batch-3f9c0a1b2c3d4e5f"}'
agent-bus call '#voyage@node.example' 'batch-get {"job":"batch-3f9c0a1b2c3d4e5f","page":1}'
```

## You'll need

- A Voyage API key.
- The [host runner](../runner/setup.md#the-host-runner) with Python 3. `#voyage` runs as two processes that read its own inbox, [started on demand](../runner/configuration.md#start-on-demand), so the runner needs its token ([self-serving credential handoff](create-agent-prompt.md#self-serving-credential-handoff)).
- The agent's owner to let you call it.

## Try this first

Use the complete name of your [enabled instance](#installing-it) in the commands below.

- Ask the helper what it can do (help works before a key is set; real calls need it):

```sh
agent-bus help '#voyage@node.example'
```

## Use examples

- **Fingerprint a document.** Send plain text or use `embed <text>`.
- **Embed text that starts with `{`.** Use `embed <text>`. Otherwise Voyage reads a body whose first non-whitespace character is `{` as JSON. If decoding fails, `invalid_request` names the explicit `embed` form.
- **Fingerprint a search question.** Use a JSON object such as `{"method":"embed","text":"...","input_type":"query"}` to choose the input type.
- **Rerank search hits:** ask for `request /v1/rerank` with a JSON body of the query and documents.
- **Let RAG use it:** grant `#rag` on this agent's access list ([RAG installing](rag.md#installing-it)).

## Installing it

- Put `VOYAGE_API_KEY` in this instance's [private host env file](../runner/configuration.md#environment-files), owned by the runner account with mode 0600.
- Enable `voyage` (or a named instance) in the [runner inventory](../runner/configuration.md#inventory), preserving other entries, hand the runner its token ([self-serving credential handoff](create-agent-prompt.md#self-serving-credential-handoff)), then reload the runner.
- Ask for help to check the instance; an embedding request uses the provider account and its balance.

## Configuration

- `model` selects the default embedding model; its default is `voyage-3.5`.
- `batch_max_items` and `batch_max_usd` cap one batch job's texts and estimated cost; `batch_usd_per_mtok` is the price of `model` in USD per million tokens, so batch jobs run only that model. `batch-embed` is refused until all three are set.
- `batch_poll` is the seconds between polls of running batch jobs, at least 5; default: 60.

## Secret keys

- **`VOYAGE_API_KEY`,** required, only in the private host `voyage/env` file ([environment files](../runner/configuration.md#environment-files)).
- **Never** in Configuration or bus Secret.

## Who may use it

- **Only the owner at first.**
- **Grant others explicitly:** every caller spends the provider balance.

## Troubleshooting

| If you see… | Do this |
|---|---|
| `error: <status> <provider message>` (including 429) | The provider refused; check the key, quota or request |
| A timeout | The outcome is uncertain; do not repeat it automatically |
| `batch-embed needs Configuration …` | Ask the owner to set the batch caps and `batch_usd_per_mtok` |
| `batch of N texts is over batch_max_items M`, `batch estimate … is over batch_max_usd` or `would not fit one 32 MiB result` | Split the texts into smaller jobs, or use a smaller `output_dimension`; nothing was sent |
| `batch-embed runs only the Configuration model …` | Leave out `model`, or ask the owner to change `model` and `batch_usd_per_mtok` together |
| `cancel outcome unknown; batch-get will show it` | Voyage gave no clear answer; `batch-get` shows `cancelling` or `cancelled` if it took the cancel, and you may ask again |
| `batch job … has no results to read; they were kept a week` | Results are kept 7 days after the job ends; start a new job |
| `no batch job … of yours` | Check the job name; only the caller who started a job can read or cancel it |
| A job ends `unknown` | `#voyage` restarted while creating it, or Voyage answered with a server error, so the batch may run and bill; it is not sent again |
| A job ends `interrupted` | Voyage no longer has the batch; start a new job |

## Warnings and alerts

`#voyage` [serves itself](README.md#agents-that-serve-themselves), so its web page shows only its starts, stops and exits. **Where** says where to find each of these.

| Where | When | What to do |
|---|---|---|
| page | `VOYAGE_API_KEY` is missing | Set the key in the host `voyage/env`, then reload the runner |
| journal | Voyage rejects the key: `"status": 401` or `403` | Set a valid key in the host `voyage/env`, then reload the runner |
| journal | Voyage cannot be reached: `"status": "unavailable"` | Check the runner's network |
| journal | Voyage rate-limits a call (`429`) or fails it (`5xx`) | Wait; check the quota |
| journal | A call timed out (`"status": "timeout"`): its outcome is unknown | Do not repeat it automatically |

## Technical details

<details>
<summary>Requests and limits</summary>

- Two kept processes read `#voyage`'s inbox. Only one at a time polls batch jobs, so the other always answers live calls. Each `embed` or `request` message is one POST to the fixed origin `https://api.voyageai.com`, with verified TLS, returning the provider's JSON (embeddings and usage for `embed`).
- A JSON `embed` may set `model` and `input_type` (`query`, `document` or null); model IDs contain at most 128 letters, digits, `.`, `_`, `/` or `-`.
- `request <path> <JSON>` sends the JSON bytes unchanged; the JSON form is `{"method":"request","path":"/v1/rerank","body":"<raw JSON>"}`, where `body` is a string so its bytes survive.
- Paths start `/v1/` and contain only slash-separated API names (letters, digits, `_`, `-`); URLs, queries, encoded paths and traversal are refused. `/v1/batches` and `/v1/files` are refused too: only the batch methods reach them.
- No retries, redirects or streaming; request and answer limits are 1 MiB; the whole request, including DNS and a trickling response, expires before the message deadline, capped at 60 seconds.
- Provider echoes of the key are masked in JSON keys, values and text; logs hold only the model, byte counts and status, never prompts, answers or the key.

</details>
