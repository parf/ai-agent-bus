"""A key holder's batch jobs over its own record: submit once, poll to the end, never resubmit (Plans/R1.1/batch.md).

The record's KV holds the jobs (batch_job.Jobs), its locks keep one process per job at a time, and its bigfile record
holds each finished job's ordered results. A provider adapter does the provider's part:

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

from batch_job import RUNNING, Jobs, Refused, ordered

JOB_NAME = r"batch-[0-9a-f]{16}"
DEFAULT_POLL = 60
# A job's lease: longer than any one provider call (provider_http.arm_deadline's 60 s ceiling).
LOCK_TTL = 120
# The result bigfile outlives the job's collection by a week: the caller reads it after the final update.
RESULT_TTL = 7 * 86400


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

    def get(self, name, caller):
        try:
            return json.dumps(self.jobs.update(self.jobs.read(name, caller)), ensure_ascii=False)
        except Refused as refused:
            return "error: " + str(refused)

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
        for entry in self.store.kv.list().get("json", []):
            name = entry.get("name")
            if not isinstance(name, str) or not re.fullmatch(JOB_NAME, name):
                continue
            listed = self.jobs.load(name)
            if listed is None or listed["state"] not in ("submitting", RUNNING):
                continue  # final: nothing to poll, so no lock either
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
        name = None
        if state != "failed":
            # The result is stored before `done` is published, so a done job always names a stored file.
            # A refused store leaves the job running; the next poll reads the results again and retries.
            name = job["job"] + ".json"
            items = ordered(job["count"], results)
            data = json.dumps({"job": job["job"], "model": job["model"], "items": items}, ensure_ascii=False).encode()
            try:
                self.store.bigfile.put(name, data, ttl=RESULT_TTL)
            except Exception as failure:
                if getattr(failure, "status", None) == 413:
                    # Too large for any bigfile: no later poll can store it, so the job ends with the reason.
                    self._tell(job, self.jobs.unstored(job, f"the results ({len(data)} bytes) exceed the bigfile limit"))
                    return
                self.log(f"batch {job['job']}: results not stored, trying again next poll: {type(failure).__name__}")
                return
        update, _ = self.jobs.finish(job, state, results, error, result_file=name)
        self._tell(job, update)
