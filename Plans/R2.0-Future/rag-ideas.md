# RAG ideas

📌 **TL;DR:** Three ideas for `#rag`, not assigned to a release. Two are built on the fingerprints it already stores: write a new document in the shape of the ones nearest to it, and draw how the stored documents relate; neither needs new embedding calls for what is already stored.
The third is stemming as an option for keyword search.

## Write similar docs

Owner, 2026-11-25: "write similar docs (use our embeddings)".

- **What:** given a stored record, a text, or a short brief, find its nearest stored records by the embeddings `#rag` already keeps, and have `#ai` write a new document that follows them: their structure, terms and facts, cited back to their sources.
- **Builds on:** [`similar`](../../docs/agents/rag.md#what-it-does) for the neighbours, and `#ai` for the writing; `#rag` stays the app that calls them and holds no provider key.
- **Limits worth keeping:** the result is a draft returned to the caller, not stored until someone upserts it; each draft is a paid `#ai` call, plus one `#voyage` call when the starting point is new text.

## Draw the graph

Owner, 2026-11-25: "draw graph; (at least support this)".

- **At least:** `#rag` answers with the relation data a drawing needs: the records of a selection as nodes, with their topics and sources, and the strongest similarities between them as weighted edges, computed from stored vectors only, so the answer is free.
- **Then:** a picture of it, such as a web-face page or an exported file, so clusters of related documents, outliers and near-duplicates can be seen.
- **Limits worth keeping:** a bounded selection (one namespace, table or topic filter) and a bounded number of edges per node, so a large namespace does not turn into a full pairwise comparison.

## Stemming as an option

- **What:** a setting that reduces words to their stem for keyword search, so a question finds a text that uses another form of the word. Russian gains most.
- **Evidence:** the [R.5 comparison](../R1.0-Release/rag/done/r5-keyword-comparison.md#results), with its [limits](../R1.0-Release/rag/done/r5-keyword-comparison.md#limits).
- **Undecided:** whether to build it is Parf's choice, later. The built-in default is unchanged.

## Not yet decided

- Which release takes any of these ideas, and whether the drawing lives in the web face, in `#rag`'s answer, or both.
