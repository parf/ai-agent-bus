# Fetch engines

📌 **TL;DR:** `#fetch get` keeps its commands and answers, and an instance can pick the engine that turns a page into Markdown: the built-in extractor, Spider Cloud (renders JavaScript), or the spider-rs html2md converter. `main:true` works with each.

## The idea

Owner, 2026-12-18: "new agent idea fetch_md - url => markdown; optionally main part only; implement Spider Cloud (API & Free Web Tool) - out of the box; add spider-rs/html2md too as an option". Then agreed to engines inside `#fetch` instead of a second agent ("ok, agree"), so one command reads a page.

| Rule | |
|---|---|
| One agent | `#fetch get` stays the only way to read a page; no `#fetch_md` |
| Engine per instance | The instance Configuration picks the engine; callers send the same `get` calls |
| `builtin` | Today's extractor, stdlib only, no JavaScript; the default |
| `spider` | Spider Cloud's scrape API returns Markdown and metadata, rendering JavaScript; works out of the box with its free access, and a key raises its limits. Every URL goes to Spider Cloud |
| `html2md` | spider-rs/html2md converts locally; the bundled extractor still fetches the page under the same allowlist |
| `main:true` | Every engine honours it; meta says whether a main block was found |
| Same answers | Plain `get` starts with the untrusted-content warning; meta `get` keeps its fields |

## Not yet decided

- Whether the `spider` engine's URL leaves the node only when the instance allowlist would also allow it, or always: the allowlist today guards the node's own connections.
- How html2md ships: a built binary in the package, or an optional host tool found on PATH.
- Spider Cloud's free limits, checked before the engine is offered as a default anywhere.
