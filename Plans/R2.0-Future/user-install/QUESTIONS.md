# User install: questions

📌 **TL;DR:** Open owner choices for the no-sudo install. Each item carries a recommendation.

## Open questions

- ❓ Q466 Which release carries the user install
  - Options: R1.1 beside the macOS work; a later R1.x; leave in R2.0
  - Recommendation: R1.1, since the macOS work and its testers are there now
- ❓ Q467 How a downloaded release passes Gatekeeper
  - Options: notarize with an Apple Developer account (owner's account and cost); setup clears the quarantine attribute on its own unpacked files
  - Recommendation: clear the attribute now; notarize before public distribution
- ❓ Q468 Where tmux comes from on a Mac without Homebrew
  - Options: we build a static tmux and ship it in the release; a per-user package manager (micromamba or pixi)
  - Recommendation: ship our static build; the package manager only as a fallback
- ❓ Q469 Default mode when setup finds no root
  - Options: switch to user mode on its own and say so; stop and ask the user to pass `--user`
  - Recommendation: stop and name `--user`, so a shared host never ends up in user mode by accident
