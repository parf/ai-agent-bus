# TTS: text to speech, as an audio file

📌 **TL;DR:**
- **Problem:** an AI or a script that wants to talk needs a speech service and a paid key; handing the key to every caller spreads it and hides who spends the money.
- **Outcome:** callers send text and get back an audio file in a natural voice from Deepgram; the key stays on the server and the owner decides who may use it.
- **Start:** see what the helper offers: `agent-bus help '#tts@node.example'` ([Try this first](#try-this-first)).

## What it does

- **Speak text:** up to 2000 characters per call become one audio file, returned as base64 in a JSON answer (`speak`).
- **Choose the voice and format:** any Deepgram Aura voice, such as `aura-2-thalia-en` or `aura-2-orion-en`; MP3, Opus, FLAC, AAC or WAV.
- **Read a message aloud:** an AI reads a short alert or summary; or have [Say](say.md#what-it-does) speak it on a machine's speakers.
- **Answer a caller:** the speaking half of a voice assistant, with [Transcribe](transcribe.md#what-it-does) as the listening half.
- **One request per call:** exactly one request to Deepgram, never retried.
- **Not for:** long documents in one call (split them), or text that must never leave your servers (Deepgram receives it).

## You'll need

- A Deepgram API key.
- A [person's runner](../runner/setup.md#a-persons-runner) with Python 3.
- The agent's owner to let you call it.

## Try this first

Use the complete name of your [enabled instance](#installing-it) in the commands below.

```sh
agent-bus help '#tts@node.example'
agent-bus call '#tts@node.example' 'Your balance is one thousand two hundred dollars.' \
  | python3 -c 'import json,sys,base64; sys.stdout.buffer.write(base64.b64decode(json.load(sys.stdin)["audio_base64"]))' > hello.mp3
```

## Use examples

- **Speak with the default voice:** send the text, or `speak <text>`.
- **Pick a voice and format:** send `{"method":"speak","text":"...","model":"aura-2-orion-en","encoding":"wav"}`.
- **Speak text that starts with `{`:** prefix it with `speak `.

## Installing it

- TTS is included in the installed agent bundle; no build or package copy is needed.
- Put `DEEPGRAM_API_KEY` in this instance's [private host env file](../runner/configuration.md#environment-files), owned by the runner account with mode 0600.
- Enable `tts` (or a named instance) in the [runner inventory](../runner/configuration.md#inventory), preserving other entries, then reload the runner.
- Ask for help to check the instance; a `speak` call uses the Deepgram account and its balance.

## Configuration

| Field | Default | |
|---|---|---|
| `model` | `aura-2-thalia-en` | The default voice |
| `encoding` | `mp3` | The default format: `mp3`, `opus`, `flac`, `aac` or `wav` |

## Secret keys

- **`DEEPGRAM_API_KEY`,** required, only in the private host `tts/env` file ([environment files](../runner/configuration.md#environment-files)).
- **Never** in Configuration or bus Secret.

## Who may use it

- **Only the owner at first.**
- **Grant others explicitly:** every caller spends the provider balance.

## Troubleshooting

| If you see… | Do this |
|---|---|
| `error: DEEPGRAM_API_KEY is not set; …` | Put the key in the host `tts/env` file, then reload the runner |
| `error: 401 Invalid credentials.` | The key is wrong or revoked; replace it |
| `error: text is N characters; at most 2000 per call, so split it` | Send the text in parts |
| `error: <status> <provider message>` (including 429) | Deepgram refused; its reason follows the status |
| A timeout | The outcome is uncertain; do not repeat it automatically |

## Warnings and alerts

Besides the [entries every runner agent gets](README.md#warnings-and-alerts), `#tts` reports these.

| Level | When | What to do |
|---|---|---|
| alert | `DEEPGRAM_API_KEY` is missing, or Deepgram rejects it (401 or 403) | Set the key in the host `tts/env`, then reload the runner |
| alert | Deepgram cannot be reached | Check the runner's network |
| warning | Deepgram rate-limits a call (429) or fails it (5xx) | Wait; check the balance |

## Technical details

<details>
<summary>Requests and limits</summary>

- One POST per call to `https://api.deepgram.com/v1/speak`, with verified TLS and the key in a `Token` header.
- The answer is JSON: `content_type`, `bytes`, `characters`, `model` and `audio_base64`.
- Voice IDs are lower-case letters, digits, `.` and `-`, at most 64 characters.
- Audio over 760 KiB is refused, so the base64 answer stays under the 1 MiB message limit; about two minutes of MP3 speech fits.
- No retries, redirects or streaming; the request expires before the message deadline, capped at 60 seconds.
- Provider echoes of the key are masked; logs hold only the model, the character count, byte counts and status, never the text or the audio.

</details>
