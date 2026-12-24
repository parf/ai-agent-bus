# R.5 Keyword comparison: with and without stemming

📌 **TL;DR:** On 1142 real documents, reducing words to their stem put the right document in the top five for 68–70% of Russian heading queries, against 60–65% today.
English barely moved (49–51% against 48–49%). On a small set of 89 documents the top-five share rose by 0 to 5 points, too little to prove a difference there.
Scored in Python with Qdrant's formula, no Qdrant server; one run, not reproduced.
This is a measurement only: it picks no winner and changes no default ([Q194](../../DECISIONS.md#recorded-decisions)).

Measured 2026-12-24 on `#rag` source at `1809177c` (app 0.4.14).

## What was compared

| Variant | How words are made |
|---|---|
| **Current** | the agent's own `tokens()`: NFKC, case-folded `\w+`, no stemming, no stop words |
| **Stemmed** | the same tokens, then Snowball: Russian for Cyrillic words (ё read as е), English for plain Latin words; identifiers with digits or `_` unchanged |
| **Word + stem** | both forms stored and searched |

- Everything else is the agent's: `chunks.py` splitting, BM25 weights k1 1.2, b 0.75, average length 128, best chunk per record.
- **What "built-in BM25" means today:** the agent makes the words itself and Qdrant adds only the `idf` weight. Qdrant's server-side model `qdrant/bm25`, which stems English by default and takes other languages as an option, is not used. Stemming English only, close to that default but without its stop words, left Russian results unchanged or slightly lower.

## Texts and queries

- **Texts:** the owner's realty documents, a snapshot of 2026-10-02. About 163 Russian, 955 English and 25 mixed Markdown files. The small set is the 89-file knowledge base alone.
- **Heading queries:** a section heading is the query, its line is removed from the document, and that document is the only right answer. Up to 3 per document, four random samples on the large set. No person judged relevance.
- **Written questions:** 28 Russian and 22 English, written from document titles before reading the bodies. The right answers were marked by the same author.

## Results

Share of queries with the right document in the top one and top five.

| Set and queries | Language | n | Top 1: current → stemmed | Top 5: current → stemmed | Top 5: word + stem |
|---|---|---|---|---|---|
| 1142 docs, headings, range of 4 samples | Russian | 301–308 | 33–36% → 37–42% | 60–65% → 68–70% | 61–63% (3 samples) |
| 1142 docs, headings, range of 4 samples | English | 1548–1555 | 22–23% → 22–23% | 48–49% → 49–51% | 44–46% (3 samples) |
| 89 docs, all headings | Russian | 135 | 53% → 62% | 90% → 90% | 90% |
| 89 docs, all headings | English | 296 | 48% → 51% | 83% → 85% | 83% |
| 1142 docs, written | Russian | 28 | 46% → 54% | 71% → 89% | 82% |
| 1142 docs, written | English | 22 | 45% → 55% | 73% → 77% | 82% |
| 89 docs, written | Russian | 28 | 57% → 64% | 89% → 93% | 96% |
| 89 docs, written | English | 22 | 68% → 68% | 86% → 91% | 91% |

- **Russian, large set:** in each sample stemming moved 25–33 queries into the top five and 7–12 out (sign test p 0.0003 to 0.009).
- **English, large set:** 73–85 in and 45–62 out; p below 0.05 in two of four samples.
- **Written questions:** too few to prove a difference (Russian, large set: 6 in, 1 out, p 0.12).
- **Check of the method:** with the right answers shuffled, top five fell to 4–6% in every variant.

## Where stemming helps and hurts

- **Helps:** the question and the text use different forms of a word. "which user actions are recorded", asked in Russian, rose from place 8 to 2.
- **Hurts:** forms of a common word merge and stop telling documents apart. "write to the agent about a listing", asked in Russian, fell from place 4 to 10.

## Limits

- Scores were computed in Python with Qdrant's documented idf formula. No Qdrant server was run, so there is no Qdrant version, index size or speed here.
- The numbers come from one run by their author. Nobody has reproduced them.
- Only keyword mode was measured; hybrid and rerank may hide part of the difference.
- A heading query counts one document as right, so a near-copy of it counts as a miss. This lowers every variant alike.
- The four samples share documents, so they are not independent.
