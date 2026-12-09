# Batch AI operations

📌 **TL;DR:** This item runs one prompt over many items, and indexes many texts into RAG, through a provider's batch API. The requests go in at once and the answers come back within hours, at about half price.
OpenRouter has a batch API, so `#ai`'s existing key can use it. Jev classification has no batch path. No agent today can keep a job for hours.
A job names, orders and recovers its updates the way [Ask AI jobs](streaming.md#ask-ai-jobs) do. Its choices are settled ([RD246–RD250](DECISIONS.md#recorded-decisions)).

## Scope

The owner added this on 2026-12-02 as R1.1 scope item 5.

| Use | What it means |
|---|---|
| Prompt over many items | One prompt applied to each item of a list, with one answer per item |
| Bulk RAG indexing | Many texts embedded and stored in one RAG namespace |

Both trade time for price: the provider answers within its window, not at once. Live chat, streaming and single calls stay synchronous.

## What providers offer

These facts come from each provider's public docs, read 2026-12-02. No provider was called.

| | OpenRouter | OpenAI | Voyage |
|---|---|---|---|
| Batch API | Yes, announced 2026-09-22 ([announcement][or-blog]) | Yes ([guide][oa-guide]) | Yes ([guide][vo-guide]) |
| Requests it takes | Chat, responses, messages and embeddings. One model and one endpoint per batch, and only models with a batch variant ([guide][or-guide]) | Responses, chat completions, embeddings and more ([guide][oa-guide]) | Embeddings, contextualized embeddings and rerank ([guide][vo-guide]) |
| Window | 24 h on most providers, up to 96 h on Google Vertex ([guide][or-guide]) | 24 h ([guide][oa-guide]) | 12 h ([guide][vo-guide]) |
| Price | Typically 50% of the sync price, shown on each model page ([guide][or-guide]) | 50% off ([guide][oa-guide]) | 33% off ([guide][vo-guide]) |
| One batch | Up to 200 MB. The request caps vary by account and are not published; a refusal states the current value ([guide][or-guide]) | 50,000 requests and 200 MB; an embeddings batch also allows at most 50,000 inputs ([guide][oa-guide]) | 100K inputs. Per organization: at most 100 jobs and 1B tokens in flight ([guide][vo-guide]) |
| Expiry | The docs say only that the provider did not finish in time ([quickstart][or-quick]) | Unfinished requests are cancelled. Completed results are kept, and only those are billed ([guide][oa-guide]) | It processes as many requests as it can. Only completed ones are billed ([guide][vo-guide]) |
| Cancel | Only for OpenAI and Google Vertex batches, enabled per organization. On other providers a cancelled batch returns no results and still bills the finished requests ([quickstart][or-quick]) | Up to 10 minutes in `cancelling`, then partial results ([guide][oa-guide]) | Completed results are kept and billed ([guide][vo-guide]) |

All three:

- Results come back out of order. Each carries a request id the caller chose ([OpenAI][oa-guide], [OpenRouter][or-guide], [Voyage][vo-guide]).
- A completed batch can contain failed requests ([OpenRouter][or-guide]).
- OpenRouter keeps stored requests and results for 30 days. So a batch cannot run where privacy settings require Zero Data Retention, and it runs on US infrastructure ([guide][or-guide]). OpenAI keeps batch files for 30 days by default, settable from 1 hour to 30 days ([guide][oa-guide]).
- OpenRouter's finish webhook needs a public HTTPS host and carries only the batch id ([quickstart][or-quick]). A node without such a host polls instead.
- With the owner's own provider key (BYOK), the provider bills the inference and OpenRouter charges only its fee ([guide][or-guide]).

## How it fits today

History, as checked on 2026-12-02: `#ai` (slice 1) and `#voyage` (slice 2) now keep batch jobs ([DONE](DONE.md#batch-ai-operations)), and `#voyage` serves itself. Before that, no agent could run a batch. Each one paired one bus call with one provider request. A batch needs a submit, polling for hours, and then a read of the results.

| Piece | Today | What a batch needs |
|---|---|---|
| `#ai` | One message at a time, one OpenAI-compatible request each (`src/agents/ai/ai.py:2`), within a 90 s deadline (`src/agents/ai/agent.json:9`). It holds only the OpenRouter key (`src/agents/ai/env.dist:2`) | A job it keeps across calls and restarts |
| `#ai` `decide` | Uses the OpenRouter Decisions API ([typed decisions](../../docs/agents/ai.md#typed-decisions)). The batch API does not take it | Jev stays one sync call per item |
| `#voyage` | One bounded JSON POST under `/v1/` per call, never streaming (`src/agents/voyage/voyage.py:2`, `:20-56`), within a 60 s deadline (`src/agents/voyage/agent.json:8`) | Voyage puts batch results in an output file ([guide][vo-guide]), and this proxy only sends a JSON object and reads its one answer |
| RAG | One Jev call per record ([technical details](../../docs/agents/rag.md#technical-details)). Voyage requests carry up to 4 chunks inline, or 32 for a large file (`src/agents/rag/core.py:21`). A large upsert runs at most 30 minutes (`src/agents/rag/rules.py:19`). RAG keeps no job or progress record ([its limits](../../docs/agents/rag.md#what-03-does-not-claim)) | An upsert that is accepted now and stored hours later |
| FileScan | Waits 30 s for an inline upsert and 30 minutes for a large one (`src/agents/filescan/filescan.py:143-144`). It has only a `status` snapshot, no jobs or progress API ([technical details](../../docs/agents/filescan.md#technical-details)) | A way to hand many files to one job |

What already fits:

- A receiver may answer twice: an `ack` now and the result later ([request and reply](../../docs/04-messaging.md#request-and-reply)).
- The agent's own KV holds a finished job's results as pages with a week's life, read only through `batch-get` by the caller who started the job ([RD252](DECISIONS.md#recorded-decisions)).
- KV holds small durable progress ([agent checklist](../../docs/10-writing-an-agent.md#suggested--when-it-helps-callers)).
- RAG writes a record's head last. So if a record's vectors never arrive, the record is not stored and the prior record is unchanged ([large files](../../docs/agents/rag.md#large-markdown-files)).
- An uncertain write is never repeated automatically ([uncertain outcomes](../../docs/04-messaging.md#timeouts-and-uncertain-outcomes)).

## A batch job

A job lives in the agent that holds the key: `#ai` for prompts over OpenRouter, `#voyage` for RAG embeddings, with one shared job helper ([RD246](DECISIONS.md#recorded-decisions)). Prompts over many items come first, then bulk RAG on the same job pattern ([RD247](DECISIONS.md#recorded-decisions)).

- **Accept:** anyone `#ai`'s ACL admits may start a job ([RD249](DECISIONS.md#recorded-decisions)). The call is checked for caller, model, size and the spend cap, then answered at once with the job's name. A job over the cap is refused before any provider call.
- **Submit:** one provider batch per job, more only when the provider's size cap forces a split, all under the job's one name. The job is recorded before the submit is sent. A restart between the send and the provider's batch id being recorded is an unknown outcome. The job says so and does not resend.
- **Wait:** the agent polls the provider and assumes no public host for a webhook. A restart resumes polling the same provider batch.
- **Collect:** results are matched to items by request id, never by position, and returned in the caller's item order. The whole result is kept in pages in the agent's own KV for 7 days, read only by the job's caller through `batch-get` (#ab-dir, 2026-12-09). The final answer gives the page count.
- **Bulk RAG:** classification stays one Jev call per record. Embeddings go in a provider batch. Each record is stored, head last, once all its vectors are in.

## Reporting back

The job follows [Ask AI jobs](streaming.md#ask-ai-jobs) in how it names, orders and recovers its updates. It does not add a second pattern. Unlike an Ask AI job (RD220), a batch job reports its state while it runs.

| Ask AI job rule | For a batch job |
|---|---|
| Each update names its job and an increasing sequence; older or duplicate updates are discarded | Same |
| An update carries the job's state and no partial answer | Each update carries the whole state so far: items done, failed and waiting, and the provider's status |
| The final answer arrives whole | The final state names every item's outcome and the number of result pages |
| On reconnect, the latest state comes without a resubmit | Same: the caller asks for the job by name |
| A second user cannot read or subscribe to the job | Only the caller who started the job can read it, results included ([RD252](DECISIONS.md#recorded-decisions)) |
| An unfinished job with no surviving worker after a restart is interrupted | The work runs at the provider, so a restart resumes polling. A job is interrupted only when its provider batch can no longer be found |

An update goes out only when the state changes, at most once per poll. The poll interval is configuration.

## Cost and limits

- **Price:** about half the sync price at OpenRouter and OpenAI, a third off at Voyage. For bulk RAG the saving covers only the embeddings, because Jev runs sync.
- **Spend:** the money is committed at submit, and a cancel cannot be relied on to stop it (see the cancel row above). So the guard runs before the submit: a per-job cap on items and estimated cost, set in Configuration ([RD249](DECISIONS.md#recorded-decisions)). The estimate uses the full price, with no batch discount, so it errs high.
- **Size:** each provider caps one batch (the table above). A job over one batch is split into several batches under the same job.
- **Time:** results can take the whole window: 24 h, 96 h on Google Vertex, 12 h at Voyage.
- **Privacy:** at OpenRouter and OpenAI the texts stay at the provider for up to 30 days, and an OpenRouter batch cannot run under Zero Data Retention. Batch is on for whoever may start a job; `#ai`'s user doc names the 30-day retention, the US infrastructure and the lack of Zero Data Retention ([RD250](DECISIONS.md#recorded-decisions)).

## When a batch expires or partly fails

| Outcome | What the job does |
|---|---|
| Some requests failed in a completed batch | Those items end failed with the provider's reason; the rest are done |
| The batch expired | Items with results are done; the rest are dropped, and the job logs an error naming them. What OpenRouter returns and bills then is not documented (checked 2026-12-02) |
| The batch was cancelled | As for expiry: the unfinished items are dropped with an error log. Through OpenRouter only OpenAI returns finished results; on other providers nothing comes back and finished requests are still billed |
| The batch failed validation | The job fails with the provider's reason |

- Unfinished items are never resubmitted automatically. A missing result does not prove the request never ran ([quickstart][or-quick], for OpenAI), and a resend can pay twice. The job drops them with an error naming each; the caller may start a new job for them ([RD248](DECISIONS.md#recorded-decisions)).
- Bulk RAG: a record whose vectors are missing is not stored, and its prior record is unchanged.

[or-guide]: https://openrouter.ai/docs/guides/features/batch-api
[or-quick]: https://openrouter.ai/docs/batch-quickstart
[or-blog]: https://openrouter.ai/blog/announcements/batch-api
[oa-guide]: https://developers.openai.com/api/docs/guides/batch
[vo-guide]: https://docs.voyageai.com/docs/batch-inference
