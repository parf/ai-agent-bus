"""A key holder's batch jobs over its own record: submit once, poll to the end, never resubmit (Plans/R1.1/batch.md).

The record's KV holds the jobs (batch_job.Jobs) and each finished job's ordered results, in pages only the record's
Owner, Maintainers and Agent can read: a caller gets them through batch-get, never a file another caller could open.
Its locks keep one process per job at a time. A provider adapter does the provider's part:

- `poll(job)` answers one of ("gone", why), ("retry", why), ("running", status, counts) or
  ("final", status, results, error); results are [{"id", "answer"} | {"id", "error"}], an unfinished item left out.
- `cancel(job)` (optional) asks the provider to stop the batch and answers its status text, or raises.

The agent checks a job's caps itself, then calls `start(caller, route, model, count, submit)`, where `submit()` sends the
batch and answers ("submitted", batch id, status), ("refused", error text) or ("unknown", why); an exception counts as
unknown. Updates go to the caller's route as {job, seq, whole state}; none goes out before the job's first state has
been answered (ack), or its lease time has passed.
"""
import json
import re
import time

from batch_job import RUNNING, Jobs, Refused, ordered, page_key

JOB_NAME = r"batch-[0-9a-f]{16}"
DEFAULT_POLL = 60
# A job's lease: longer than any one provider call (provider_http.arm_deadline's 60 s ceiling).
LOCK_TTL = 120
# A finished job's result pages are kept a week, then removed: the caller reads them after the final update.
RESULT_TTL = 7 * 86400
# One result page: under the KV value limit (512 KiB) and well inside one bus answer with the job's state.
PAGE_BYTES = 384 * 1024


def job_request(word, request, error):
    """(job name, page) of a batch-get, or (job name, None) of another job method; page counts from 1."""
    if not isinstance(request, dict) or not isinstance(request.get("job"), str) or not re.fullmatch(JOB_NAME, request["job"]):
        raise error(word + " takes a job name")
    allowed = {"job", "page"} if word == "batch-get" else {"job"}
    page = request.get("page")
    if set(request) - allowed or ("page" in request and (type(page) is not int or page < 1)):
        raise error(word + (" takes a job name and an optional page, a whole number from 1" if word == "batch-get"
                            else " takes exactly a job name"))
    return request["job"], page


def stored_bytes(value):
    """An upper bound of value's bytes as the daemon stores it (core/kv.go kvEncode): compact JSON, but with U+2028 and
    U+2029 escaped as six bytes each, where UTF-8 takes three."""
    text = json.dumps(value, ensure_ascii=False)
    return len(text.encode()) + 3 * (text.count("\u2028") + text.count("\u2029"))


def page_bytes(page):
    """The bytes of one stored page, {"items": [...]}, as it is written: the envelope and separators counted."""
    return stored_bytes({"items": page})


# {"items": []} and the ", " between two items.
PAGE_ENVELOPE, ITEM_SEPARATOR = page_bytes([]), 2


def pages(items):
    """The items cut into pages of at most PAGE_BYTES each as stored; an item too large for any page fails instead."""
    cut, page, size = [], [], PAGE_ENVELOPE
    for item in items:
        encoded = stored_bytes(item)
        if PAGE_ENVELOPE + encoded > PAGE_BYTES:
            item = {"item": item["item"], "outcome": "failed", "error": f"its answer exceeds {PAGE_BYTES} bytes"}
            encoded = stored_bytes(item)
        if page and size + ITEM_SEPARATOR + encoded > PAGE_BYTES:
            cut.append(page)
            page, size = [], PAGE_ENVELOPE
        size += encoded + (ITEM_SEPARATOR if page else 0)
        page.append(item)
    if page:
        cut.append(page)
    return cut


def poll_interval(config, error):
    value = config.get("batch_poll", DEFAULT_POLL)
    if type(value) is not int or value < 5:
        raise error("batch_poll is whole seconds, at least 5")
    return value


class CancelRefused(Exception):
    """The provider answered the cancel with a clear refusal: the job runs on."""


class Runner:
    """`send(route, text)` sends an update; `log(line)` writes the agent's log, never an item's text."""

    def __init__(self, store, provider, send, log, now=time.time):
        self.store, self.provider, self.send, self.log, self.now = store, provider, send, log, now
        self.jobs = Jobs(store.kv, log, now)
        self.last_poll = 0.0
        self.open = True  # a job may be unfinished: a whole poll that sees none says otherwise; a caller sets it again
        self.started = None  # the job the last start() answered for, to ack once that answer is sent

    def _lock(self, name):
        """The job's lease, or None when another process holds it (409) or the lock cannot be taken (logged)."""
        try:
            return self.store.locks.try_acquire(name, ttl=LOCK_TTL)
        except Exception as error:
            if getattr(error, "status", None) != 409:
                self.log(f"batch {name}: lock not taken, polling it later: {type(error).__name__} {getattr(error, 'status', '')}".rstrip())
            return None

    @staticmethod
    def _release(lease):
        if lease is not None:
            try:
                lease.release()
            except Exception:
                pass

    def _tell(self, job, update):
        if update is not None:
            try:
                self.send(job["route"], json.dumps(update, ensure_ascii=False))
            except Exception:
                self.log(f"batch {job['job']}: update {update['seq']} not delivered; batch-get answers it")

    @staticmethod
    def _answer(update):
        return json.dumps(update, ensure_ascii=False)

    def start(self, caller, route, model, count, submit):
        """Record the job, submit it once and answer its first state (seq 1), or the provider's refusal.
        Nothing is sent before this answer, so a caller's `call` gets it and not an update."""
        job = self.jobs.create(caller, route, model, count)
        self.started = job["job"]
        lease = self._lock(job["job"])
        try:
            try:
                outcome = submit()
            except Exception as error:
                # The submit may have reached the provider: recorded as unknown, never sent again.
                return self._answer(self.jobs.unknown(job, type(error).__name__))
            if outcome[0] == "refused":
                self.jobs.not_submitted(job, outcome[1].removeprefix("error: "))
                return outcome[1]
            if outcome[0] == "submitted" and isinstance(outcome[1], str) and outcome[1]:
                return self._answer(self.jobs.submitted(job, outcome[1], outcome[2] or "validating"))
            why = outcome[1] if outcome[0] == "unknown" else "the provider accepted the batch without an id"
            return self._answer(self.jobs.unknown(job, why.removeprefix("error: ")))
        finally:
            self._release(lease)

    def get(self, name, caller, page=None):
        """The job's latest state; with a page, also that page of its results, to the caller who started it only."""
        try:
            job = self.jobs.read(name, caller)
        except Refused as refused:
            return "error: " + str(refused)
        state = self.jobs.update(job)
        if page is None:
            return self._answer(state)
        if job.get("pages") and self.now() - job.get("finished", 0) > RESULT_TTL:
            # Past its week, a page is refused even before the poll that removes it runs.
            job = {**job, "expired": True, "pages": 0}
        if not job.get("pages"):
            return f"error: batch job {name} has no results to read" + ("; they were kept a week" if job.get("expired") else "")
        if page > job["pages"]:
            return f"error: batch job {name} has {job['pages']} result pages"
        try:
            state["results"] = self.store.kv.get(page_key(name, page), kind="json")["items"]
        except Exception as error:
            return f"error: result page {page} of batch job {name} is not readable now ({type(error).__name__}); ask again"
        state["page"] = page
        return self._answer(state)

    def cancel(self, name, caller):
        """Ask the provider to stop the caller's running job; the next poll collects what finished."""
        try:
            job = self.jobs.read(name, caller)
        except Refused as refused:
            return "error: " + str(refused)
        refused = self._not_cancellable(job)
        if refused:
            return refused
        lease = self._lock(name)
        if lease is None:
            return f"error: batch job {name} is busy; ask again in a minute"
        try:
            # Read again under the lease: a poll may have finished the job since.
            job = self.jobs.load(name)
            refused = self._not_cancellable(job)
            if refused:
                return refused
            try:
                status = self.provider.cancel(job)
            except CancelRefused as refused:
                return f"error: the provider refused the cancel: {refused}; the job runs on"
            except Exception as error:
                status, why = None, type(error).__name__
            else:
                why = "no clear answer"
            if status is None:
                # A server error, a timeout or an unreadable answer: the cancel may have been taken. Polling shows it.
                self.log(f"batch {name}: cancel outcome unknown ({why}); polling shows it")
                return "error: cancel outcome unknown; batch-get will show it"
            self.log(f"batch {name}: cancel asked by its caller; the provider says {status}")
            # The answer carries the new state; no update goes out before it.
            self.jobs.observe(job, status, job.get("counts") or {})
            return self._answer(self.jobs.update(job))
        finally:
            self._release(lease)

    def _not_cancellable(self, job):
        if job is None or job["state"] != RUNNING:
            return f"error: batch job {job['job'] if job else ''} is {job['state'] if job else 'gone'}; nothing to cancel"
        if not job.get("acked") and self.now() - job["created"] <= LOCK_TTL:
            return f"error: batch job {job['job']} is starting; ask again in a minute"
        return None

    def due(self, config, error):
        return self.now() - self.last_poll >= poll_interval(config, error)

    def poll(self, keep=None):
        """Poll every running job this process can lock; a job submitting in another process is left alone.
        `keep`, when given, runs before each job: it renews whatever lets this process poll, and an error stops the tick."""
        self.last_poll = self.now()
        unfinished = False
        for entry in self.store.kv.list().get("json", []):
            name = entry.get("name")
            if not isinstance(name, str) or not re.fullmatch(JOB_NAME, name):
                continue
            listed = self.jobs.load(name)
            if listed is not None and listed.get("orphan_pages"):
                self._clean(name, listed["orphan_pages"])
                continue
            if listed is not None and listed.get("pages") and self.now() - listed.get("finished", 0) > RESULT_TTL:
                self._expire(listed)
                continue
            if listed is None or listed["state"] not in ("submitting", RUNNING):
                continue  # final: nothing to poll, so no lock either
            unfinished = True
            if not listed.get("acked") and self.now() - listed["created"] <= LOCK_TTL:
                continue  # its first state may not have reached the caller yet: no update may overtake it
            if keep is not None:
                keep()
            lease = self._lock(name)
            if lease is None:
                continue
            try:
                job = self.jobs.load(name)
                if job is None:
                    continue
                if job["state"] == "submitting" and self.now() - job["created"] > LOCK_TTL:
                    # Older than any submit's lease, so no process is still submitting it:
                    # a restart cut it between record and batch id.
                    self._tell(job, self.jobs.unknown(job, "the agent restarted before the provider batch id was recorded"))
                elif job["state"] == RUNNING:
                    self._poll_one(job)
            finally:
                self._release(lease)
        self.open = unfinished

    def _expire(self, job):
        """A week after the job finished: its result pages go, and its state says so. Safe to repeat."""
        for page in range(1, job["pages"] + 1):
            try:
                self.store.kv.delete(page_key(job["job"], page), kind="json")
            except Exception as error:
                if getattr(error, "status", None) != 404:
                    self.log(f"batch {job['job']}: result page {page} not removed, trying again next poll: {type(error).__name__}")
                    return
        self.jobs.expire(job["job"])
        self.log(f"batch {job['job']}: results removed a week after the job finished")

    def _clean(self, name, count):
        """Remove result pages 1..count of a failed job that names none of them; a refusal leaves it to the next poll."""
        for page in range(1, count + 1):
            try:
                self.store.kv.delete(page_key(name, page), kind="json")
            except Exception as error:
                if getattr(error, "status", None) != 404:
                    self.log(f"batch {name}: unnamed result page {page} not removed, trying again next poll: {type(error).__name__}")
                    return
        self.jobs.cleaned(name)

    def _poll_one(self, job):
        try:
            seen = self.provider.poll(job)
        except Exception as error:
            self.log(f"batch {job['job']}: poll failed, asking again next time: {type(error).__name__}")
            return
        if seen[0] == "gone":
            self._tell(job, self.jobs.interrupted(job, seen[1]))
            return
        if seen[0] == "retry":
            self.log(f"batch {job['job']}: {seen[1]}, asking again next time")
            return
        if seen[0] == "running":
            self._tell(job, self.jobs.observe(job, seen[1], seen[2] or {}))
            return
        _, state, results, error = seen
        cut = []
        if state != "failed":
            # The pages are stored before `done` is published, so a done job's pages are always there.
            # A refused write leaves the job running; the next poll reads the results again and writes them again.
            cut = pages(ordered(job["count"], results))
            for number, page in enumerate(cut, 1):
                try:
                    self.store.kv.set(page_key(job["job"], number), {"items": page}, kind="json")
                except Exception as failure:
                    if getattr(failure, "status", None) == 413:
                        # Over the record's KV limits: no later poll can store it, so the job ends with the reason,
                        # and the pages already written go, since no state will ever name them. The job keeps their
                        # count first, so a refused delete or a restart leaves them to the next poll, never forever.
                        self._tell(job, self.jobs.unstored(job, f"result page {number} of {len(cut)} exceeds the store's limits",
                                                           orphans=number - 1))
                        if number > 1:
                            self._clean(job["job"], number - 1)
                        return
                    self.log(f"batch {job['job']}: results not stored, trying again next poll: {type(failure).__name__}")
                    return
        update, _ = self.jobs.finish(job, state, results, error, result_pages=len(cut),
                                     items=[item for page in cut for item in page] if state != "failed" else None)
        self._tell(job, update)
