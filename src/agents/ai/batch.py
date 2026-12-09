"""#ai's batch jobs: one prompt over many items through OpenRouter's batch API (Plans/R1.1/batch.md).

`batch {model, prompt, items, max_tokens}` checks the caps, records the job, submits one provider batch and answers
the job's name; `batch-get {job}` answers the latest state to the caller who started it. A kept process polls the
running jobs between messages and sends the caller an update on each state change (job, increasing seq, whole state).
"""
import json
import math
import re
import time
import urllib.parse

from batch_job import FINAL_PROVIDER, RUNNING, Jobs, Refused, custom_id, ordered
from provider_http import ProxyError

MODEL_ID = r"[A-Za-z0-9._/~:@+-]{1,128}"
JOB_NAME = r"batch-[0-9a-f]{16}"
CONFIG_KEYS = {"batch_max_items", "batch_max_usd", "batch_poll"}
DEFAULT_MAX_TOKENS = 1024
DEFAULT_POLL = 60
# One submit and one finished batch's results: the provider takes up to 200 MB, a kept process reads less.
SUBMIT_MAX = 32 * 1024 * 1024
RESULTS_MAX = 32 * 1024 * 1024
# The result bigfile outlives the job's collection by a week: the caller reads it after the final update.
RESULT_TTL = 7 * 86400
LOCK_TTL = 120


def batch_call(body):
    """("batch", argument) or ("batch-get", job name), or None when the body is not a batch method."""
    for word in ("batch-get", "batch"):
        if body.startswith(word + " ") and body[len(word) + 1:].lstrip().startswith("{"):
            request = json.loads(body[len(word) + 1:])
            return parse(word, request)
    if body.lstrip().startswith("{"):
        try:
            request = json.loads(body)
        except ValueError:
            return None
        if isinstance(request, dict) and request.get("method") in ("batch", "batch-get"):
            word = request["method"]
            return parse(word, {k: v for k, v in request.items() if k != "method"})
    return None


def parse(word, request):
    if not isinstance(request, dict):
        raise ProxyError(word + " takes a JSON object")
    if word == "batch-get":
        if set(request) != {"job"} or not isinstance(request["job"], str) or not re.fullmatch(JOB_NAME, request["job"]):
            raise ProxyError("batch-get takes exactly a job name")
        return word, request["job"]
    if not set(request) <= {"model", "prompt", "items", "max_tokens"} or "prompt" not in request or "items" not in request:
        raise ProxyError("batch takes prompt, items and an optional model and max_tokens")
    items, prompt = request["items"], request["prompt"]
    if not isinstance(prompt, str) or not prompt:
        raise ProxyError("batch prompt is text")
    if not isinstance(items, list) or not items or not all(isinstance(i, str) and i for i in items):
        raise ProxyError("batch items are a list of texts")
    tokens = request.get("max_tokens", DEFAULT_MAX_TOKENS)
    if type(tokens) is not int or tokens < 1:
        raise ProxyError("batch max_tokens is a positive whole number")
    return word, {"model": request.get("model"), "prompt": prompt, "items": items, "max_tokens": tokens}


def caps(config):
    """(max items, max USD) from Configuration; a batch is refused until both are set (RD249)."""
    items, money = config.get("batch_max_items"), config.get("batch_max_usd")
    if type(items) is not int or items < 1 or not isinstance(money, (int, float)) or isinstance(money, bool) \
            or not math.isfinite(money) or money <= 0:
        raise ProxyError("batch needs Configuration batch_max_items and batch_max_usd, positive finite numbers")
    return items, float(money)


def poll_interval(config):
    value = config.get("batch_poll", DEFAULT_POLL)
    if type(value) is not int or value < 5:
        raise ProxyError("batch_poll is whole seconds, at least 5")
    return value


def list_price(call, model):
    """The model's highest list price per token across its endpoints, input and output, with no batch discount."""
    status, result = call("model", "GET", "/models/" + urllib.parse.quote(model, safe="/:@+~._-") + "/endpoints")
    if isinstance(result, str):
        raise ProxyError("cannot price " + model + ": " + result.removeprefix("error: "))
    prices = []
    for endpoint in result["data"]["endpoints"]:
        pricing = endpoint.get("pricing") or {}
        price = (float(pricing["prompt"]), float(pricing["completion"]))
        if not all(math.isfinite(p) and p >= 0 for p in price):
            raise ProxyError("cannot price " + model + ": the provider lists a price that is not a finite number of 0 or more")
        prices.append(price)
    if not prices:
        raise ProxyError("cannot price " + model + ": it lists no endpoints")
    return max(p for p, _ in prices), max(c for _, c in prices)


def estimate(argument, prices):
    """Input at about four characters a token, plus every item's whole max_tokens out, at list price."""
    characters = sum(len(argument["prompt"]) + len(item) for item in argument["items"])
    return characters / 4 * prices[0] + len(argument["items"]) * argument["max_tokens"] * prices[1]


def request_body(argument, model):
    return json.dumps({
        "endpoint": "/v1/chat/completions",
        "model": model,
        "requests": [{"custom_id": custom_id(i), "body": {
            "messages": [{"role": "system", "content": argument["prompt"]}, {"role": "user", "content": item}],
            "max_tokens": argument["max_tokens"]}} for i, item in enumerate(argument["items"])],
    }, ensure_ascii=False).encode()


class Batches:
    """#ai's batch methods over one record: its KV holds the jobs, its locks keep one process per job at a time,
    its bigfile record holds each finished job's results. `call(name, verb, path, payload=None, limit=None)` is
    one provider request answering (status, JSON or error text); `send(route, text)` sends an update."""

    def __init__(self, store, call, send, log, now=time.time):
        self.store, self.call, self.send, self.log, self.now = store, call, send, log, now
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

    def _tell(self, job, update):
        if update is not None:
            try:
                self.send(job["route"], json.dumps(update, ensure_ascii=False))
            except Exception:
                self.log(f"batch {job['job']}: update {update['seq']} not delivered; batch-get answers it")

    def start(self, argument, caller, route, config):
        max_items, max_usd = caps(config)
        model = argument["model"] or config.get("model")
        if not isinstance(model, str) or not re.fullmatch(MODEL_ID, model):
            raise ProxyError("set Configuration model or provide a batch model")
        count = len(argument["items"])
        if count > max_items:
            return f"error: batch of {count} items is over batch_max_items {max_items}; nothing was sent"
        cost = estimate(argument, list_price(self.call, model))
        if not cost <= max_usd:  # a NaN estimate is refused too
            return f"error: batch estimate {cost:.4f} USD at list price is over batch_max_usd {max_usd:g}; nothing was sent"
        payload = request_body(argument, model)
        if len(payload) > SUBMIT_MAX:
            return f"error: batch request exceeds {SUBMIT_MAX} bytes; split the items"
        job = self.jobs.create(caller, route, model, count)
        self.started = job["job"]
        lease = self._lock(job["job"])
        # The answer is the job's first state (seq 1). Nothing is sent before it, so a caller's
        # `call` gets this answer and not an update; the poller sends every later change.
        try:
            try:
                status, result = self.call("batch", "POST", "/batches", payload)
            except Exception as error:
                # The submit may have reached the provider: recorded as unknown, never sent again.
                return self._answer(self.jobs.unknown(job, type(error).__name__))
            if isinstance(result, str) and status >= 500:
                # A server error does not prove the batch was not taken: unknown, never sent again.
                return self._answer(self.jobs.unknown(job, result.removeprefix("error: ")))
            if isinstance(result, str):
                self.jobs.not_submitted(job, result.removeprefix("error: "))
                return result
            if not isinstance(result.get("id"), str) or not result["id"]:
                return self._answer(self.jobs.unknown(job, "the provider accepted the batch without an id"))
            return self._answer(self.jobs.submitted(job, result["id"], result.get("status") or "validating"))
        finally:
            if lease is not None:
                try:
                    lease.release()
                except Exception:
                    pass

    @staticmethod
    def _answer(update):
        return json.dumps(update, ensure_ascii=False)

    def get(self, name, caller):
        try:
            return json.dumps(self.jobs.update(self.jobs.read(name, caller)), ensure_ascii=False)
        except Refused as refused:
            return "error: " + str(refused)

    def due(self, config):
        return self.now() - self.last_poll >= poll_interval(config)

    def poll(self):
        """Poll every running job this process can lock; a job submitting in another process is left alone."""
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
                try:
                    lease.release()
                except Exception:
                    pass

    def _poll_one(self, job):
        try:
            status, result = self.call("batch", "GET", "/batches/" + urllib.parse.quote(job["batch"], safe=""), None, RESULTS_MAX)
        except Exception as error:
            self.log(f"batch {job['job']}: poll failed, asking again next time: {type(error).__name__}")
            return
        if status in (404, 410):
            self._tell(job, self.jobs.interrupted(job, f"the provider batch {job['batch']} is gone ({status})"))
            return
        if isinstance(result, str):
            self.log(f"batch {job['job']}: poll refused, asking again next time: {status}")
            return
        state = result.get("status")
        if state not in FINAL_PROVIDER or (state == "completed" and result.get("results") is None):
            self._tell(job, self.jobs.observe(job, state, result.get("request_counts") or {}))
            return
        error = (result.get("error") or {}).get("message") if isinstance(result.get("error"), dict) else None
        results = [self._result(one) for one in (result.get("results") or []) if isinstance(one, dict)]
        name = None
        if state != "failed":
            # The result is stored before `done` is published, so a done job always names a stored file.
            # A refused store leaves the job running; the next poll reads the results again and retries.
            name = job["job"] + ".json"
            items = ordered(job["count"], results)
            try:
                self.store.bigfile.put(name, json.dumps({"job": job["job"], "model": job["model"], "items": items},
                                                        ensure_ascii=False).encode(), ttl=RESULT_TTL)
            except Exception as failure:
                self.log(f"batch {job['job']}: results not stored, trying again next poll: {type(failure).__name__}")
                return
        update, _ = self.jobs.finish(job, state, results, error, result_file=name)
        self._tell(job, update)

    @staticmethod
    def _result(one):
        rid = one.get("custom_id")
        if one.get("error"):
            error = one["error"]
            return {"id": rid, "error": error.get("message", "failed") if isinstance(error, dict) else str(error)}
        try:
            text = one["response"]["body"]["choices"][0]["message"]["content"]
        except (KeyError, IndexError, TypeError):
            return {"id": rid, "error": "the provider answer has no assistant text"}
        return {"id": rid, "answer": text} if isinstance(text, str) else {"id": rid, "error": "the provider answer has no assistant text"}
