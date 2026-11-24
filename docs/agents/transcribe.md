# Transcribe: speech to text

📌 **TL;DR:**
- **Problem:** turning a recording into text needs a speech service and a paid key; handing the key to every caller spreads it and hides who spends the money.
- **Outcome:** callers send a link to an audio file, or the audio itself, and get back the text from Deepgram; the key stays on the server and the owner decides who may use it.
- **Start:** see what the helper offers: `agent-bus help '#transcribe@node.example'` ([Try this first](#try-this-first)).

## What it does

- **Transcribe a link:** Deepgram fetches an https audio or video file itself, so its size is not limited by the bus (`transcribe`).
- **Transcribe sent audio:** up to about 750 KiB of audio as base64 in the call.
- **Who said what:** `diarize` adds the text split by speaker.
- **Any language:** the language is detected unless you name it, or `multi` for mixed speech.
- **Clean text:** punctuation, numbers and amounts are formatted, so "one thousand two hundred dollars" reads `$1,200`.
- **One request per call:** exactly one request to Deepgram, never retried.
- **Not for:** listening to a microphone (a separate power), or audio that must never leave your servers (Deepgram receives it).

## You'll need

- A Deepgram API key.
- A [person's runner](../runner/setup.md#a-persons-runner) with Python 3.
- The agent's owner to let you call it.

## Try this first

Use the complete name of your [enabled instance](#installing-it) in the commands below.

```sh
agent-bus help '#transcribe@node.example'
agent-bus call '#transcribe@node.example' 'https://dpgr.am/spacewalk.wav'
```

## Use examples

- **Transcribe a link:** send the https link, or `transcribe <link>`.
- **Transcribe a local file:** send `{"method":"transcribe","audio_base64":"<base64>","content_type":"audio/mpeg"}`.
- **Split a call by speaker:** add `"diarize":true`; the answer adds `paragraphs`.
- **Fix the language:** add `"language":"en-US"`, or `"multi"`.
- **Close the loop:** [TTS](tts.md#what-it-does) speaks the answer an AI writes from this text.

## Installing it

- Transcribe is included in the installed agent bundle; no build or package copy is needed.
- Put `DEEPGRAM_API_KEY` in this instance's [private host env file](../runner/configuration.md#environment-files), owned by the runner account with mode 0600.
- Enable `transcribe` (or a named instance) in the [runner inventory](../runner/configuration.md#inventory), preserving other entries, then reload the runner.
- Ask for help to check the instance; a `transcribe` call uses the Deepgram account and its balance.

## Configuration

| Field | Default | |
|---|---|---|
| `model` | `nova-3` | The default model |
| `language` | unset: detect | A language code such as `en`, or `multi` |

## Secret keys

- **`DEEPGRAM_API_KEY`,** required, only in the private host `transcribe/env` file ([environment files](../runner/configuration.md#environment-files)).
- **Never** in Configuration or bus Secret.

## Who may use it

- **Only the owner at first.**
- **Grant others explicitly:** every caller spends the provider balance.
- **A link is fetched by Deepgram:** callers can make Deepgram download any public https address; it never reaches the runner host's network.

## Troubleshooting

| If you see… | Do this |
|---|---|
| `error: DEEPGRAM_API_KEY is not set; …` | Put the key in the host `transcribe/env` file, then reload the runner |
| `error: 401 Invalid credentials.` | The key is wrong or revoked; replace it |
| `error: 400 <reason>` | Deepgram could not fetch or decode the audio; its reason follows |
| `error: send exactly one of url and audio_base64` | Send a link or the audio, not both |
| A timeout | Long recordings take longer; the outcome is uncertain, so do not repeat it automatically |

## Warnings and alerts

Besides the [entries every runner agent gets](README.md#warnings-and-alerts), `#transcribe` reports these.

| Level | When | What to do |
|---|---|---|
| alert | `DEEPGRAM_API_KEY` is missing, or Deepgram rejects it (401 or 403) | Set the key in the host `transcribe/env`, then reload the runner |
| alert | Deepgram cannot be reached | Check the runner's network |
| warning | Deepgram rate-limits a call (429) or fails it (5xx) | Wait; check the balance |

## Technical details

<details>
<summary>Requests and limits</summary>

- One POST per call to `https://api.deepgram.com/v1/listen` with `smart_format`, verified TLS and the key in a `Token` header.
- The answer is JSON: `transcript`, `confidence`, `duration` in seconds, `model`, and `language` when detected; `paragraphs` with `diarize`.
- Model IDs are lower-case letters, digits, `.` and `-`, at most 64 characters; `content_type` is an `audio/…` or `video/…` type.
- The message limit of 1 MiB bounds sent audio; a link has no such bound.
- No retries, redirects or streaming; the request expires before the message deadline, capped at 60 seconds.
- Provider echoes of the key are masked; logs hold only the model, byte counts and status, never the audio or the text.

</details>
