"""Batch jobs a key-holding agent keeps across calls and restarts (Plans/R1.1/batch.md, RD246-RD249).

Provider-neutral: the agent submits and polls; this module records the job in the agent's own KV before the submit,
names and orders its updates as Ask AI jobs do (Plans/R1.1/streaming.md#ask-ai-jobs), lets only the caller who started
a job read it, matches results to items by request id, never by position, and drops unfinished items at expiry or a
provider's cancel with one error naming each, never resubmitting (RD248).
"""
import re
import secrets
import time

PREFIX = "batch-"
# A job's states. Only "running" is polled; every other one is final.
RUNNING, DONE, FAILED, UNKNOWN, INTERRUPTED = "running", "done", "failed", "unknown", "interrupted"
FINAL_PROVIDER = {"completed", "failed", "expired", "cancelled"}
REASON_MAX = 300
ITEM = re.compile(r"item-(0|[1-9][0-9]{0,8})")


class Refused(ValueError):
    """A call the job store refuses; its text is the whole answer."""


def custom_id(index):
    """The request id the provider carries back for the item at this position in the caller's list."""
    return f"item-{index}"


def index_of(request_id, count):
    """The caller's position named by a request id, or None for an id this job never sent."""
    match = ITEM.fullmatch(request_id) if isinstance(request_id, str) else None
    index = int(match.group(1)) if match else -1
    return index if 0 <= index < count else None


def reason(text):
    text = " ".join(str(text).split())
    return text if len(text) <= REASON_MAX else text[:REASON_MAX - 1] + "…"


def page_key(job, page):
    """The KV name of a finished job's result page: never a job name, so a poll does not take it for a job."""
    return f"{job}.page-{page}"


def ordered(count, results):
    """Every item in the caller's order: results are matched by request id (never by position), and an item with no
    result is "dropped". Each result is {"id", "answer"} or {"id", "error"}; a repeated or foreign id is ignored."""
    by_index = {}
    for result in results:
        index = index_of(result.get("id"), count)
        if index is not None and index not in by_index:
            by_index[index] = result
    items = []
    for index in range(count):
        result = by_index.get(index)
        if result is None:
            items.append({"item": index, "outcome": "dropped"})
        elif "error" in result:
            items.append({"item": index, "outcome": "failed", "error": reason(result["error"])})
        else:
            items.append({"item": index, "outcome": "done", "answer": result["answer"]})
    return items


class Jobs:
    """The jobs of one agent, one JSON value each in its own record's KV (kv is that record's RecordKV)."""

    def __init__(self, kv, log, now=time.time):
        self.kv, self.log, self.now = kv, log, now

    def _save(self, job):
        self.kv.set(job["job"], job, kind="json")

    def _bump(self, job, **changes):
        job.update(changes)
        job["seq"] += 1
        self._save(job)
        return self.update(job)

    def create(self, caller, route, model, count):
        """Record a job before its submit is sent: a restart after the send and before the provider's batch id is
        recorded then finds it unsubmitted and says the outcome is unknown, never sending it again."""
        job = {"job": PREFIX + secrets.token_hex(8), "caller": caller, "route": route, "model": model, "count": count,
               "created": int(self.now()), "seq": 0, "state": "submitting", "provider_status": None, "batch": None,
               "counts": {"completed": 0, "failed": 0}, "acked": False}
        self._save(job)
        return job

    def submitted(self, job, batch_id, status):
        return self._bump(job, state=RUNNING, batch=batch_id, provider_status=status)

    def not_submitted(self, job, why):
        """The submit was refused before the provider took it: nothing ran and nothing is billed."""
        return self._bump(job, state=FAILED, error=reason(why))

    def unknown(self, job, why):
        """The submit may have reached the provider, but no batch id came back: never sent again (it may run)."""
        self.log(f"batch {job['job']}: the submit's outcome is unknown and it is not sent again: {reason(why)}")
        return self._bump(job, state=UNKNOWN, error=reason(why))

    def ack(self, name):
        """The caller has the job's first state: updates may follow it now. One atomic field edit, never a rewrite:
        a poller holding the job's lease may have saved a later state (done, with its result) in the meantime."""
        self.kv.json(name, {"op": "set", "key": "acked", "value": True})

    def load(self, name):
        if not isinstance(name, str) or not name.startswith(PREFIX):
            return None
        try:
            job = self.kv.get(name, kind="json")
        except Exception:
            return None
        return job if isinstance(job, dict) and job.get("job") == name else None

    def read(self, name, caller):
        """The job for the caller who started it. Anyone else gets the same answer as for no job at all."""
        job = self.load(name)
        if job is None or job.get("caller") != caller:
            raise Refused(f"no batch job {name} of yours")
        return job

    def observe(self, job, status, counts):
        """A poll that saw the provider batch still running: an update only when its status or counts changed."""
        counts = {k: int(counts.get(k) or 0) for k in ("completed", "failed")}
        if job["provider_status"] == status and job.get("counts") == counts:
            return None
        return self._bump(job, provider_status=status, counts=counts)

    def finish(self, job, status, results, error=None, result_pages=0, items=None):
        """The provider batch reached a final status. Returns the update and the items in the caller's order;
        `items`, when given, are those already ordered (and stored), else they are ordered from `results`."""
        if status == "failed":
            return self._bump(job, state=FAILED, provider_status=status, error=reason(error or "the provider failed the batch")), []
        items = items if items is not None else ordered(job["count"], results)
        dropped = [custom_id(i["item"]) for i in items if i["outcome"] == "dropped"]
        if dropped:
            # RD248: unfinished items are dropped with one error naming each; nothing is resubmitted.
            self.log(f"batch {job['job']}: provider batch {job['batch']} ended {status}; dropped unfinished items: {', '.join(dropped)}")
        failed = {custom_id(i["item"]): i["error"] for i in items if i["outcome"] == "failed"}
        return self._bump(job, state=DONE, provider_status=status, dropped=dropped, failed=failed,
                          counts={"completed": sum(i["outcome"] == "done" for i in items), "failed": len(failed)},
                          pages=result_pages, finished=int(self.now())), items

    def expire(self, name):
        """The result pages are gone: one atomic field edit, so a concurrent ack or edit is not lost."""
        self.kv.json(name, {"op": "set", "key": "pages", "value": 0}, {"op": "set", "key": "expired", "value": True})

    def unstored(self, job, why, orphans=0):
        """The finished results cannot be stored at all (too large): the job ends failed, naming why. `orphans` counts
        the pages already written that no state names: kept on the job until a poll has removed them."""
        self.log(f"batch {job['job']}: results not stored: {reason(why)}")
        return self._bump(job, state=FAILED, error=reason(why), **({"orphan_pages": orphans} if orphans else {}))

    def cleaned(self, name):
        """The orphaned result pages are gone: one atomic field edit."""
        self.kv.json(name, {"op": "set", "key": "orphan_pages", "value": 0})

    def interrupted(self, job, why):
        """The provider batch can no longer be found (404 or 410): the job ends without results."""
        self.log(f"batch {job['job']}: interrupted: {reason(why)}")
        return self._bump(job, state=INTERRUPTED, error=reason(why))

    @staticmethod
    def update(job):
        """The whole state so far, as each update and batch-get carry it: never an item's text."""
        counts = job.get("counts") or {}
        done, failed = counts.get("completed", 0), counts.get("failed", 0)
        state = {"job": job["job"], "seq": job["seq"], "state": job["state"], "provider_status": job["provider_status"],
                 "items": job["count"], "done": done, "failed": failed,
                 "waiting": job["count"] - done - failed if job["state"] == RUNNING else 0}
        for key in ("error", "dropped", "pages", "expired"):
            if job.get(key):
                state[key] = job[key]
        if job.get("failed") and isinstance(job["failed"], dict):
            state["failed_items"] = job["failed"]
        return state
