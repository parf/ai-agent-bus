# User install: decisions

📌 **TL;DR:** Dated decisions for the no-sudo install; substance lives in the [README](README.md#scope).

## Decisions

- ✅ UID.1 A separate user mode beside the root install, with no `sudo` at any step (owner, 2026-12-04)
- ✅ UID.2 Its own plan directory (owner, 2026-12-04)
- ✅ UID.4 macOS only for now; Linux moves to follow-up (owner, 2026-12-04)
- ✅ UID.3 User mode accepts that much of the root mode's security is off; the root install stays for shared hosts (owner, 2026-12-04)
- ✅ UID.5 Ships in R1.1, beside the macOS work (Q466; owner, 2026-12-04)
- ✅ UID.6 Gatekeeper: setup clears the quarantine attribute on its own files; notarize before public distribution (Q467; owner, 2026-12-04)
- ✅ UID.7 tmux: our static build ships in the release; a per-user package manager only as fallback (Q468; owner, 2026-12-04)
- ✅ UID.8 With no root and no mode flag, setup stops and names `--user-install` (Q469; owner, 2026-12-04)
- ✅ UID.9 The mode flag is `--user-install`; the shipped `--user=a=b` account mapping keeps its name (#ab-ceo, 2026-12-04; the `--user` spelling was only plan wording)
- ✅ UID.10 kitty: the pinned `.dmg` with its sha256 and signing Team ID in the repo, verified before install; no `installer.sh` piped to a shell; offline or a mismatch skips kitty (T-89 brief, owner-approved process; 2026-12-04)
