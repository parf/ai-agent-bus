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

from batch_job import FINAL_PROVIDER, custom_id
from batch_runner import JOB_NAME, LOCK_TTL, Runner, poll_interval as runner_poll_interval
from provider_http import ProxyError

MODEL_ID = r"[A-Za-z0-9._/~:@+-]{1,128}"
CONFIG_KEYS = {"batch_max_items", "batch_max_usd", "batch_poll"}
DEFAULT_MAX_TOKENS = 1024
# One submit and one finished batch's results: the provider takes up to 200 MB, a kept process reads less.
SUBMIT_MAX = 32 * 1024 * 1024
RESULTS_MAX = 32 * 1024 * 1024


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
    return runner_poll_interval(config, ProxyError)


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


class OpenRouter:
    """The provider adapter for OpenRouter's batch API: results come inline on the batch once it is final.
    `call(name, verb, path, payload=None, limit=None)` is one provider request answering (status, JSON or error text)."""

    def __init__(self, call):
        self.call = call

    def submit(self, payload):
        status, result = self.call("batch", "POST", "/batches", payload)
        if isinstance(result, str):
            # A server error does not prove the batch was not taken: unknown, never sent again.
            return ("unknown", result) if status >= 500 else ("refused", result)
        return "submitted", result.get("id"), result.get("status")

    def poll(self, job):
        status, result = self.call("batch", "GET", "/batches/" + urllib.parse.quote(job["batch"], safe=""), None, RESULTS_MAX)
        if status in (404, 410):
            return "gone", f"the provider batch {job['batch']} is gone ({status})"
        if isinstance(result, str):
            return "retry", f"poll refused: {status}"
        state = result.get("status")
        if state not in FINAL_PROVIDER or (state == "completed" and result.get("results") is None):
            return "running", state, result.get("request_counts") or {}
        error = (result.get("error") or {}).get("message") if isinstance(result.get("error"), dict) else None
        return "final", state, [self._result(one) for one in (result.get("results") or []) if isinstance(one, dict)], error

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


class Batches(Runner):
    """#ai's batch methods over its own record, on the shared runner (batch_runner.py)."""

    def __init__(self, store, call, send, log, now=time.time):
        super().__init__(store, OpenRouter(call), send, log, now)
        self.call = call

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
        return super().start(caller, route, model, count, lambda: self.provider.submit(payload))

    def due(self, config):
        return super().due(config, ProxyError)
