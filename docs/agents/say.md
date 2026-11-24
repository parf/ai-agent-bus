# Say: speak aloud on this machine

📌 **TL;DR:**
- **Problem:** an AI or a script on the bus cannot get the attention of the person at the desk; a notification is easy to miss.
- **Outcome:** callers send text and this machine speaks it through its own speakers, in a Deepgram voice or a local one, and answers when it has finished.
- **Start:** `agent-bus call '#say@node.example' 'The build is green.'` ([Try this first](#try-this-first)).

## What it does

- **Speak text aloud:** up to 2000 characters per call, played on this machine's speakers; the answer comes when speaking has ended (`say`).
- **A natural voice:** with a Deepgram key, a Deepgram voice speaks; any Aura voice can be named.
- **Works without a key:** speech-dispatcher (`spd-say`) or espeak-ng speaks instead, free and offline.
- **One at a time:** calls queue, so two messages never talk over each other.
- **Not for:** an audio file to keep or send on ([TTS](tts.md#what-it-does) returns one), or a machine nobody sits at.

## You'll need

- A desktop session with sound on the machine: PipeWire, PulseAudio or ALSA.
- The [user-account runner](../runner/setup.md#a-persons-user-account-runner) of the person at that machine, with this agent's sandbox off: the sandbox hides the sound server.
- A Deepgram API key for the Deepgram voice, or `spd-say` or `espeak-ng` installed.
- The agent's owner to let you call it.

## Try this first

Use the complete name of your [enabled instance](#installing-it) in the commands below.

```sh
agent-bus help '#say@node.example'
agent-bus call '#say@node.example' 'The build is green.'
```

## Use examples

- **Speak with the default voice:** send the text, or `say <text>`.
- **Pick a voice:** send `{"method":"say","text":"...","model":"aura-2-orion-en"}`.
- **Use the free local voice:** send `{"method":"say","text":"...","engine":"espeak-ng"}`.
- **Hear about important mail:** subscribe an AI to [IMAP](imap.md#what-it-does) and have it call `#say` for urgent messages.

## Installing it

- Say is included in the installed agent bundle; no build or package copy is needed.
- Enable `say` in the user-account runner's [inventory](../runner/configuration.md#inventory) with `"sandbox": "off"`, then reload that runner.
- For the Deepgram voice, put `DEEPGRAM_API_KEY` in the instance's [private host env file](../runner/configuration.md#environment-files), owned by the runner account with mode 0600.
- Ask for help to check the instance, then send one short sentence.

## Configuration

| Field | Default | |
|---|---|---|
| `engine` | `auto` | `auto` uses Deepgram when the key is set, else the first local engine found; or `deepgram`, `spd-say`, `espeak-ng` |
| `model` | `aura-2-thalia-en` | The Deepgram voice |

## Secret keys

- **`DEEPGRAM_API_KEY`,** optional, only in the private host `say/env` file ([environment files](../runner/configuration.md#environment-files)).
- **Never** in Configuration or bus Secret.

## Who may use it

- **Only the owner at first.**
- **Grant others with care:** a grantee can make this machine talk at any hour, and with the key every call spends the Deepgram balance.

## Troubleshooting

| If you see… | Do this |
|---|---|
| `error: no desktop audio session: …` | Run `say` in the user-account runner of the person at the machine, with its sandbox off |
| `error: nothing can speak here: …` | Set `DEEPGRAM_API_KEY`, or install speech-dispatcher or espeak-ng |
| `error: no audio player here: …` | Install `pw-play`, `paplay` or `aplay` |
| `error: <player> failed (<code>): <reason>` | The sound server refused; check that the desktop session is running |
| `error: <status> <provider message>` | Deepgram refused; its reason follows the status |
| `error: speaking did not finish before the deadline` | Send shorter text, or a longer deadline |

## Warnings and alerts

Besides the [entries every runner agent gets](README.md#warnings-and-alerts), `#say` reports these.

| Level | When | What to do |
|---|---|---|
| alert | Deepgram rejects the key (401 or 403) | Replace the key in the host `say/env`, then reload the runner |
| warning | Deepgram rate-limits a call (429) or fails it (5xx) | Wait, or name a local engine |

## Technical details

<details>
<summary>Engines, players and limits</summary>

- Deepgram: one POST to `https://api.deepgram.com/v1/speak` for a WAV, with the key in a `Token` header; the first of `pw-play`, `paplay` or `aplay` plays it from a temporary file that is deleted afterwards.
- Local engines: `spd-say -w` or `espeak-ng`, which speak through the sound server themselves.
- One call at a time; text is at most 2000 characters; speaking ends before the message deadline, capped at five minutes.
- The answer is JSON: `spoken`, `engine`, `player`, `characters` and `seconds`.
- Logs hold only the model, the character count, byte counts and status, never the text; provider echoes of the key are masked.

</details>
