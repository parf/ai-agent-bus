# Release 1.1.2 publication

📌 **TL;DR:** R1.1 was published as 1.1.2 on 2026-12-07: the 1.1.0 code (rc5 `fbee4ddd`), with two release-workflow fixes. The `v1.1.0` and `v1.1.1` tags have no release ([RD243](../DECISIONS.md#recorded-decisions)).

## Pre-publication checks

- Product: rc5 `fbee4ddd`, deployed on the development node and checked on the owner's Mac ([release step](../TODO.md#r11-release-step)). Since rc5, only tests, fixtures, smoke, npm tooling and the workflow changed.
- `src/smoke.sh --normal` green on rc5 (1611/0). `--slow all` had three red shards, all test-side (J222, J223, J224); their reruns on `fcc38e81` were green, and `container_image` was green on `62491423e`.

## Failed tags

| Tag | Run | Failure | Fix |
|---|---|---|---|
| `v1.1.0` (`68facff8`) | [47761442545](https://github.com/parf/ai-agent-bus/actions/runs/47761442545) | `darwin-tmux` asked for the retired `macos-14` image | `42c10bfd`: `macos-15`, deployment target 11.0 checked per slice |
| `v1.1.1` (`29fcdfe2`) | [47763637237](https://github.com/parf/ai-agent-bus/actions/runs/47763637237) | `tar … \| grep -q` under pipefail failed on a found match (SIGPIPE) | `947d545e`: whole outputs read before testing; every pipe audited twice |

## Published release

- [GitHub release v1.1.2](https://github.com/parf/ai-agent-bus/releases/tag/v1.1.2): not a draft or prerelease, 11 assets: 8 archives, `SHA256SUMS` and the two macOS client npm tarballs. Tag targets `6d66a968987e387cca3b385a8f50402859a9fe8a`. [Run 47765265348](https://github.com/parf/ai-agent-bus/actions/runs/47765265348): all 6 jobs succeeded.
- Downloaded archives: `sha256sum -c` 8/8, `src/release-verify.sh --os 'linux darwin'` passed; binaries report 1.1.2 with stamp `6d66a968`.

| Archive | SHA256 |
|---|---|
| agent-bus-1.1.2-darwin-aarch64 | `07986ed71df36f1eedf96beaaf13421712bd66bb93c3bf1d74c0d7863109faad` |
| agent-bus-1.1.2-darwin-x86_64 | `528dc97ebb5a0fb97a862bec0858fa3faa82109098f4f2332de7fe163cf7f0a6` |
| agent-bus-1.1.2-linux-aarch64 | `87409ddb53087c43a530f9f1cfa0e9f301196c600f1d9f7c1adfff08230b24f8` |
| agent-bus-1.1.2-linux-x86_64 | `eb47870d88d40182e5b59ef857a1802b4eaf670b971ac312ca5132e2b880a377` |
| agent-bus-client-1.1.2-darwin-aarch64 | `6447e307a65a4ff1d76a0ac172ee4e2c1b073d6c8993e92203cfb9a9962fb3f0` |
| agent-bus-client-1.1.2-darwin-x86_64 | `0c5bf74a76c964435348aa36dfd15320ac78a3570ea3bb827e83ff4349736916` |
| agent-bus-client-1.1.2-linux-aarch64 | `954a65b6eab8963932935f3a1e911bbab2ec8f3673a46ec44b6f3a9a04d46800` |
| agent-bus-client-1.1.2-linux-x86_64 | `0e437396b3611056bb7e8eb3c42e4c87d5161c55be86808d37ac83adf7a42242` |

## npm

- Eight packages at 1.1.2, wrapped from the downloaded archives: `ai-agent-bus`, `ai-agent-bus-client`, `-linux-x64`, `-linux-arm64`, `-client-linux-x64`, `-client-linux-arm64`, `-client-darwin-x64`, `-client-darwin-arm64`. Platform packages first, with the publish token.
- Before publishing, `src/npm/container-check.sh` passed 7/7, once its fixture had tmux and bubblewrap. Each registry `dist.integrity` equals the local tarball's sha512. The two macOS client packages took about 8 minutes to appear. A clean `npm install ai-agent-bus@1.1.2` runs `agent-bus` and `agent-busd`, both 1.1.2 with stamp `6d66a968`.
- `ai-agent-bus-sdk` was not published.

## Docker Hub

- `docker.io/parf/agent-bus:1.1.2` and `:latest`, built from the downloaded Linux x86_64 archive; `src/container/acceptance.sh` 12 passed, 0 failed.
- Both tags have digest `sha256:a5576dde6e049030e1fc9b0f1f955f19504ff7804231dcfff6c1047825fde4f8`. A clean pull runs `agent-bus --version`: 1.1.2, stamp `6d66a968`.
