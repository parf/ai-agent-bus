# say changelog

## 1.0.4

Declares its extra asks in agent.json; callers send it only those.

## 1.0.3

say speaks on macOS with the built-in voice, picks an output device, and runs with its sandbox off by default.

## 1.0.2

Plays named or supplied sounds on the configured output device and can speak with a named voice.

## 1.0.1

- `devices` lists the audio outputs; Configuration `device` plays on one of them, through `pw-play --target` or `paplay --device`.
- espeak-ng renders to a WAV that the player plays, so it reaches the chosen device; it is now tried before `spd-say`.

## 1.0.0

First release: plays a named sound or an audio file on the host's speakers, and speaks text in a Deepgram voice or through a local engine.
