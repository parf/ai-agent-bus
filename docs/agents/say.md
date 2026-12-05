# Say: sound and speech on this machine

📌 **TL;DR:**
- **Problem:** an AI or a script on the bus cannot get the attention of the person at the desk; a notification is easy to miss.
- **Outcome:** callers play a sound or an audio file on this machine's speakers, or have text spoken in a Deepgram or local voice; the answer comes when it has finished.
- **Start:** `agent-bus call '#say@node.example' message` ([Try this first](#try-this-first)).

## What it does

- **Play a sound:** a name from the desktop sound theme (`bell`, `message`, `complete`, `dialog-warning` and more), or one you configure (`play`).
- **Play any audio file:** send it as base64, up to the message limit (`play`).
- **List the sounds:** every name `play` accepts (`sounds`).
- **Pick the speaker:** list the outputs (`devices`) and set `device`, so sound reaches a USB speaker even when the default output is a muted monitor.
- **Speak text aloud:** up to 2000 characters per call; text that is not a sound name is spoken (`say`).
- **A natural voice:** with a Deepgram key, a Deepgram voice speaks; any Aura voice can be named.
- **Works without a key:** espeak-ng or speech-dispatcher (`spd-say`) speaks instead, free and offline; on macOS, the system `say` voice.
- **One at a time:** calls queue, so two messages never talk over each other.
- **Not for:** an audio file to keep or send on ([TTS](tts.md#what-it-does) returns one), or a machine nobody sits at.

## You'll need

- A desktop session with sound on the machine: PipeWire, PulseAudio or ALSA on Linux; macOS needs nothing more, and `sox` (`brew install sox`) only to play a sound on a chosen `device`.
- The [user-account runner](../runner/setup.md#a-persons-user-account-runner) of the person at that machine, with this agent's sandbox off: the sandbox hides the sound server.
- A Deepgram API key for the Deepgram voice, or `spd-say` or `espeak-ng` installed.
- The agent's owner to let you call it.

## Try this first

Use the complete name of your [enabled instance](#installing-it) in the commands below.

```sh
agent-bus help '#say@node.example'
agent-bus call '#say@node.example' sounds
agent-bus call '#say@node.example' message
agent-bus call '#say@node.example' 'The build is green.'
```

## Use examples

- **Play a named sound:** send the name, or `play <name>`.
- **Play your own file:** send `{"method":"play","audio_base64":"<base64>"}`; any format the player reads (WAV, OGG, FLAC, MP3).
- **Name your own sounds:** set `sounds` in Configuration, then play them by name.
- **Speak with the default voice:** send the text, or `say <text>`; `say` is needed only for text that is also a sound name.
- **Pick a voice:** send `{"method":"say","text":"...","model":"aura-2-orion-en"}`.
- **Use the free local voice:** send `{"method":"say","text":"...","engine":"espeak-ng"}`.
- **Hear nothing:** ask for `devices`; set Configuration `device` to the `name` of the speaker you listen to.
- **Hear about important mail:** subscribe an AI to [IMAP](imap.md#what-it-does) and have it call `#say` for urgent messages.

## Installing it

- Say is included in the installed agent bundle; no build or package copy is needed.
- Enable `say` in the user-account runner's [inventory](../runner/configuration.md#inventory), then reload that runner. It runs with its sandbox off by default, since the sandbox hides the sound server.
- For the Deepgram voice, put `DEEPGRAM_API_KEY` in the instance's [private host env file](../runner/configuration.md#environment-files), owned by the runner account with mode 0600.
- Ask for help to check the instance, then play `message`.

## Configuration

| Field | Default | |
|---|---|---|
| `sounds` | none | Your own sounds: a name (a–z, 0–9, `_`, `-`) to an absolute file path; a name here wins over the theme |
| `engine` | `auto` | `auto` uses Deepgram when the key is set, else the first local engine found; or `deepgram`, `spd-say`, `espeak-ng`; on macOS `deepgram` or `say` |
| `model` | `aura-2-thalia-en` | The Deepgram voice |
| `device` | the default output | An output `name` from `devices`: on Linux a PipeWire or PulseAudio sink, such as `alsa_output.usb-Bose_Corporation_Bose_USB_Audio-00.analog-surround-51`, played with `pw-play` or `paplay`; on macOS an output name, such as `MacBook Pro Speakers`, spoken with `say -a` and played with `sox`. A name this machine does not have is refused with the list it has; `spd-say` ignores it |

## Secret keys

- **`DEEPGRAM_API_KEY`,** optional, only in the private host `say/env` file ([environment files](../runner/configuration.md#environment-files)).
- **Never** in Configuration or bus Secret.

## Who may use it

- **Only the owner at first.**
- **Grant others with care:** a grantee can make this machine talk at any hour, and with the key every call spends the Deepgram balance.

## Troubleshooting

| If you see… | Do this |
|---|---|
| `error: no sound named '<name>'; …` | Ask for `sounds` and use a listed name |
| `error: no output named '<device>' here; outputs: …` | Set `device` to one of the listed outputs, or leave it empty for the default |
| `error: no desktop audio session: …` | Run `say` in the user-account runner of the person at the machine, with its sandbox off |
| `error: nothing can speak here: …` | Set `DEEPGRAM_API_KEY`, or install speech-dispatcher or espeak-ng |
| `error: no audio player here: …` | Install `pw-play`, `paplay` or `aplay` |
| The answer arrives but nothing is heard | The output is muted or another speaker; ask for `devices` and set `device` |
| `error: playing on a chosen device needs …` | Install `pw-play` or `paplay`; `aplay` cannot name a desktop output. On macOS install `sox`; `afplay` plays only on the default output |
| `error: <player> failed (<code>): <reason>` | The sound server refused; check that the desktop session is running |
| `error: <status> <provider message>` | Deepgram refused; its reason follows the status |
| `error: playing did not finish before the deadline` | Send shorter text or audio, or a longer deadline |

## Warnings and alerts

Besides the [entries every runner agent gets](README.md#warnings-and-alerts), `#say` reports these.

| Level | When | What to do |
|---|---|---|
| alert | Deepgram rejects the key (401 or 403) | Replace the key in the host `say/env`, then reload the runner |
| warning | Deepgram rate-limits a call (429) or fails it (5xx) | Wait, or name a local engine |

## Technical details

<details>
<summary>Engines, players and limits</summary>

- Deepgram: one POST to `https://api.deepgram.com/v1/speak` for a WAV, with the key in a `Token` header; the first of `pw-play`, `paplay` or `aplay` plays it from a temporary file that is deleted afterwards; `device` is passed as `pw-play --target` or `paplay --device`.
- Sounds: the freedesktop theme in `/usr/share/sounds/freedesktop/stereo`, then Configuration `sounds`; sent audio goes to a temporary file that is deleted afterwards.
- Local engines: `espeak-ng -w` writes a WAV that the player plays, so `device` applies; `spd-say -w` speaks through speech-dispatcher's own output.
- Devices: `pactl list short sinks` and `pactl get-default-sink`; the answer is `devices` (`name`, `state`) and `default`. On macOS `say -a ?`; the answer is `devices` (`name`, `id`) and an empty `default`, the system's choice.
- macOS: `say` speaks, with `-a <device>` for a chosen output; sounds come from `/System/Library/Sounds` (`glass`, `ping` and the rest); `afplay` plays on the default output and `sox -t coreaudio <device>` on a chosen one; no sandbox applies.
- One call at a time; text is at most 2000 characters; playing ends before the message deadline, capped at five minutes.
- The answer is JSON: `played` and `player` for a sound; `spoken` (characters), `engine` and `player` for speech; `seconds` for both.
- Logs hold only the model, the character count, byte counts and status, never the text; provider echoes of the key are masked.

</details>
