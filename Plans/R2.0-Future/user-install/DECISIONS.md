# User install: decisions

📌 **TL;DR:** Dated decisions for the no-sudo install; substance lives in the [README](README.md#scope).

## Decisions

- ✅ UID.1 A separate user mode beside the root install, with no `sudo` at any step (owner, 2026-12-04)
- ✅ UID.2 Its own plan directory (owner, 2026-12-04)
- ✅ UID.4 macOS only for now; Linux moves to follow-up (owner, 2026-12-04)
- ✅ UID.3 User mode accepts that much of the root mode's security is off; the root install stays for shared hosts (owner, 2026-12-04)
