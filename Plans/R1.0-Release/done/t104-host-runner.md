# T-104 The host runner

📌 **TL;DR:** Implementation landed at `5df09b14`. The node migration finished in the 1.0.68 deploy.

## Implementation

- Owner, 2026-12-05: the system runner setup makes is the host runner, named by its role; each user-account runner gets a `/var/lib/agent-bus/<login>-runner` link. Built on branch `ab-w2b/T-104`; the contract is [the host runner](../../../docs/runner/setup.md#the-host-runner).
- Owner, 2026-12-06: the host runner's bus name is the bare `#runner@<realm>`, not a role-named record; named runners stay `#runner/<role>`, and `host` stays a reserved role. The two are separate records; the daemon's backup keys and the web Runners page accept the bare name.
- Batch verification plan: run the commits' listed tests and mutants M28–M38 in the final pass.
## One-off migration

The owner ran this migration in the 1.0.68 restart window. The steps below record the plan for that window. See [the landing and deploy result](../DONE.md#t-104-the-host-runner).

| Old | New |
|---|---|
| account `parf-ab-runner` (uid kept) | `agent-bus-runner` |
| `/var/lib/agent-bus/parf-ab-runner/` and everything in it | `/var/lib/agent-bus/runner/` |
| `agent-bus-runner@parf.service`, template `agent-bus-runner@.service` | `agent-bus-runner.service` |
| bus record `#runner/parf@parf.us` | `#runner@parf.us`, owner `parf`; the old record is removed |

  1. Deploy the release with T-104, then `systemctl disable --now agent-bus-runner@parf.service`.
  2. `usermod -l agent-bus-runner -d /var/lib/agent-bus/runner -m parf-ab-runner` and `groupmod -n agent-bus-runner parf-ab-runner`: the directory moves whole and keeps its uid, so every token and work directory stays the runner's.
  3. `agent-bus-setup --runner install --dry-run`, then without `--dry-run`: it keeps the account and directory, writes `agent-bus-runner.service`, creates `#runner@parf.us`, writes `runner.env` with its token and starts it.
  4. Carry the old record's grants and references over before removing it; unregistering deletes its references in one commit:
     - `agent-bus ls '#runner/parf@parf.us'` and note its `allow` and `maintainers` (on 2026-12-06: `@owner` and `#ab-ceo`); add each to the new record with `agent-bus manage '#runner@parf.us' --add-to-set-allow=<names> --add-to-set-maintainers=<names>`.
     - List every other record whose allow, maintainers or deliver-to (`subs`; a group's members are its allow) names it, and every schedule sent to it or held by it; point each at `#runner@parf.us`:

       ```sh
       OLD='#runner/parf@parf.us'
       agent-bus ls --all | jq -r --arg old "$OLD" '.[] | select(.name != $old)
         | select([(.allow // [])[], (.maintainers // [])[], (.subs // [])[]] | map(sub("\\(.*\\)$"; "")) | index($old)) | .name'
       agent-bus schedule list | jq -r --arg old "$OLD" '.schedules[] | select(.target == $old) | .id'
       agent-bus schedule list "$OLD"
       ```

     - Only then, as `parf`: `agent-bus unregister '#runner/parf@parf.us'`. The agents it served stay registered and their kept tokens still work.
  5. With no named runner left: `rm /etc/systemd/system/agent-bus-runner@.service; systemctl daemon-reload`.
  6. `agent-bus-setup --runner refresh --user-runner` adds `/var/lib/agent-bus/parf-runner`.
  7. Check: `agent-bus call '#runner@parf.us' status` serves the agents the old runner served; `agent-bus ls '#runner@parf.us'` has the allow and maintainers noted in step 4; the first two step 4 queries print nothing; `src/check-deploy.sh` passes. Update every other place that names it: team rules and deploy commands.
