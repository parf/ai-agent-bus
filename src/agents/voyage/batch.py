"""#voyage's batch jobs: many texts embedded through Voyage's batch API (Plans/R1.1/batch.md).

`batch-embed {texts, model, input_type, output_dimension}` checks the caps, records the job, uploads one input file,
creates one Voyage batch and answers the job's first state; `batch-get {job}` answers the latest state and
`batch-cancel {job}` asks Voyage to stop the batch, both only to the caller who started it. The kept process polls
the running jobs between messages (shared/batch_runner.py) and stores each finished job's vectors in its bigfile record.
"""
import json
import math
import re
import secrets
import signal
import time
import urllib.parse

from batch_job import custom_id
from batch_runner import JOB_NAME, LOCK_TTL, CancelRefused, Runner, poll_interval as runner_poll_interval
from provider_http import MAX_BYTES, ProxyError, arm_deadline, connect, redact

MODEL_ID = r"[A-Za-z0-9._/-]{1,128}"
CONFIG_KEYS = {"batch_max_items", "batch_max_usd", "batch_poll", "batch_usd_per_mtok"}
METHODS = ("batch-embed", "batch-get", "batch-cancel")
DIMENSIONS = (256, 512, 1024, 2048)
DEFAULT_DIMENSION = 1024
# A vector's float in the result's JSON, with its separator: about 22 bytes for a 17-digit float, with room.
FLOAT_BYTES = 24
RESULT_MAX = 32 * 1024 * 1024
# One finished batch's output or error file, read whole by a kept process.
DOWNLOAD_MAX = 64 * 1024 * 1024
WAITING = {"validating", "in_progress", "finalizing", "cancelling"}
# Voyage's status is a free string (its Batch object reference lists no values); the guide names these final ones.
# A batch past its window "prepares the results it has completed": any other status that names a result file is final.
FINAL = {"completed", "cancelled", "failed"}


def batch_call(body):
    """(method, argument) for a batch method, or None when the body is not one."""
    for word in METHODS:
        if body.startswith(word + " ") and body[len(word) + 1:].lstrip().startswith("{"):
            return parse(word, json.loads(body[len(word) + 1:]))
    if body.lstrip().startswith("{"):
        try:
            request = json.loads(body)
        except ValueError:
            return None
        if isinstance(request, dict) and request.get("method") in METHODS:
            return parse(request["method"], {k: v for k, v in request.items() if k != "method"})
    return None


def parse(word, request):
    if not isinstance(request, dict):
        raise ProxyError(word + " takes a JSON object")
    if word in ("batch-get", "batch-cancel"):
        if set(request) != {"job"} or not isinstance(request["job"], str) or not re.fullmatch(JOB_NAME, request["job"]):
            raise ProxyError(word + " takes exactly a job name")
        return word, request["job"]
    if not set(request) <= {"texts", "model", "input_type", "output_dimension"} or "texts" not in request:
        raise ProxyError("batch-embed takes texts and an optional model, input_type and output_dimension")
    texts = request["texts"]
    if not isinstance(texts, list) or not texts or not all(isinstance(t, str) and t for t in texts):
        raise ProxyError("batch-embed texts are a list of texts")
    if request.get("input_type") not in (None, "query", "document"):
        raise ProxyError("input_type must be query, document or null")
    dimension = request.get("output_dimension")
    if dimension is not None and dimension not in DIMENSIONS:
        raise ProxyError("output_dimension is 256, 512, 1024 or 2048")
    return word, {"texts": texts, "model": request.get("model"), "input_type": request.get("input_type"),
                  "output_dimension": dimension}


def finite(value, minimum):
    return isinstance(value, (int, float)) and not isinstance(value, bool) and math.isfinite(value) and value > minimum


def caps(config):
    """(max items, max USD, USD per million tokens): a batch is refused until all three are set (RD249)."""
    items, money, price = config.get("batch_max_items"), config.get("batch_max_usd"), config.get("batch_usd_per_mtok")
    if type(items) is not int or items < 1 or not finite(money, 0):
        raise ProxyError("batch-embed needs Configuration batch_max_items and batch_max_usd, positive finite numbers")
    if not finite(price, 0):
        raise ProxyError("batch-embed needs Configuration batch_usd_per_mtok, the model's price per million tokens: "
                         "Voyage publishes no price an agent can read")
    return items, float(money), float(price)


def estimate(texts, price):
    """Every text at about four characters a token, at the configured price, with no batch discount."""
    return sum(len(text) for text in texts) / 4 / 1e6 * price


def input_file(texts):
    return "".join(json.dumps({"custom_id": custom_id(i), "body": {"input": [text]}}, ensure_ascii=False) + "\n"
                   for i, text in enumerate(texts)).encode()


def multipart(fields, name, content):
    boundary = "voyage-batch-" + secrets.token_hex(12)
    parts = [f'--{boundary}\r\nContent-Disposition: form-data; name="{k}"\r\n\r\n{v}\r\n'.encode() for k, v in fields.items()]
    parts.append(f'--{boundary}\r\nContent-Disposition: form-data; name="file"; filename="{name}"\r\n'
                 'Content-Type: application/jsonl\r\n\r\n'.encode() + content + b"\r\n")
    return b"".join(parts) + f"--{boundary}--\r\n".encode(), "multipart/form-data; boundary=" + boundary


class Deadline:
    """One SIGALRM deadline over several provider requests: a submit or a poll ends inside its job's lease."""

    def __init__(self, envelope):
        self.envelope = envelope

    def __enter__(self):
        self.timer, remaining = arm_deadline(self.envelope)
        self.end = time.monotonic() + remaining
        return self

    def remaining(self):
        left = self.end - time.monotonic()
        if left <= 0:
            raise TimeoutError()
        return left

    def __exit__(self, *_):
        signal.setitimer(signal.ITIMER_REAL, 0)
        signal.signal(signal.SIGALRM, self.timer)


class TooLarge(ProxyError):
    """An answer over this agent's read limit: reading it again cannot succeed."""


class Voyage:
    """The provider adapter for Voyage's batch API: an uploaded JSONL input file, results in output and error files."""

    def __init__(self, origin, key, envelope):
        self.base, self.key, self.envelope = urllib.parse.urlsplit(origin), key, envelope

    def _request(self, deadline, verb, path, body=None, content_type="application/json", limit=MAX_BYTES):
        connection = connect(self.base, deadline.remaining())
        try:
            headers = {"Authorization": "Bearer " + self.key}
            if body is not None:
                headers["Content-Type"] = content_type
            connection.request(verb, path, body, headers)
            response = connection.getresponse()
            raw = response.read(limit + 1)
            if len(raw) > limit:
                raise TooLarge(f"Voyage answer exceeds {limit} bytes")
            return response.status, raw
        finally:
            connection.close()

    def _json(self, status, raw):
        """The answer's JSON, or the provider's error as text."""
        try:
            value = json.loads(raw)
        except (ValueError, UnicodeError):
            value = None
        if status >= 300 or not isinstance(value, dict):
            error = value.get("detail", value.get("error", value)) if isinstance(value, dict) else raw.decode("utf-8", "replace")
            message = error.get("message", error) if isinstance(error, dict) else error
            text = message if isinstance(message, str) else json.dumps(message, ensure_ascii=False)
            return f"error: {status} {redact(text, self.key)[:300]}"
        return value

    def submit(self, texts, request_params):
        with Deadline(self.envelope) as deadline:
            body, content_type = multipart({"purpose": "batch"}, "batch.jsonl", input_file(texts))
            try:
                uploaded = self._json(*self._request(deadline, "POST", "/v1/files", body, content_type))
            except Exception as error:
                # No batch exists without its create call, and a stored file is not billed.
                return "refused", f"error: the input file was not uploaded ({type(error).__name__}); nothing was sent"
            if isinstance(uploaded, str) or not isinstance(uploaded.get("id"), str):
                return "refused", uploaded if isinstance(uploaded, str) else "error: Voyage gave the input file no id"
            created = json.dumps({"endpoint": "/v1/embeddings", "completion_window": "12h",
                                  "request_params": request_params, "input_file_id": uploaded["id"]}).encode()
            status, raw = self._request(deadline, "POST", "/v1/batches", created)
            result = self._json(status, raw)
            if isinstance(result, str):
                # A server error does not prove the batch was not created: unknown, never sent again.
                return ("unknown", result) if status >= 500 else ("refused", result)
            return "submitted", result.get("id"), result.get("status")

    def poll(self, job):
        with Deadline({}) as deadline:
            status, raw = self._request(deadline, "GET", "/v1/batches/" + urllib.parse.quote(job["batch"], safe=""))
            if status in (404, 410):
                return "gone", f"the provider batch {job['batch']} is gone ({status})"
            batch = self._json(status, raw)
            if isinstance(batch, str):
                return "retry", f"poll refused: {status}"
            state = batch.get("status")
            files = batch.get("output_file_id") or batch.get("error_file_id")
            if state in WAITING:
                return "running", state, batch.get("request_counts") or {}
            if state not in FINAL and not files:
                return "retry", f"Voyage batch status {str(state)[:40]!r} is not one this agent knows"
            if state == "failed":
                return "final", state, [], self._failure(batch.get("errors"))
            results = []
            for field, read in (("output_file_id", self._output), ("error_file_id", self._error)):
                if batch.get(field):
                    try:
                        status, raw = self._request(deadline, "GET", "/v1/files/" + urllib.parse.quote(batch[field], safe="")
                                                    + "/content", limit=DOWNLOAD_MAX)
                    except TooLarge:
                        # Every later poll would read the same file: the job ends failed, naming why.
                        return "final", "failed", [], f"the {field.split('_')[0]} file exceeds {DOWNLOAD_MAX} bytes"
                    if status >= 300:
                        return "retry", f"{field.split('_')[0]} file not read: {status}"
                    for line in raw.splitlines():
                        if line.strip():
                            row = read(json.loads(line))
                            if row is not None:
                                results.append(row)
            return "final", state, results, None

    @staticmethod
    def _output(row):
        try:
            vector = row["response"]["body"]["data"][0]["embedding"]
        except (KeyError, IndexError, TypeError):
            return {"id": row.get("custom_id"), "error": "the Voyage answer has no vector"}
        if not isinstance(vector, list) or not all(isinstance(x, (int, float)) and not isinstance(x, bool) for x in vector):
            return {"id": row.get("custom_id"), "error": "the Voyage answer has no vector"}
        return {"id": row.get("custom_id"), "answer": vector}

    @staticmethod
    def _failure(errors):
        rows = errors.get("data") if isinstance(errors, dict) else None
        messages = [str(row.get("message")) for row in rows or [] if isinstance(row, dict) and row.get("message")]
        return "; ".join(messages) or "Voyage failed the batch"

    @staticmethod
    def _error(row):
        response = row.get("response")
        if not isinstance(response, dict):
            return None  # no response: Voyage never ran it (expired or cancelled); dropped and logged, never resent
        error = row.get("error") if isinstance(row.get("error"), dict) else {}
        message = error.get("message") or response.get("message") or "failed"
        return {"id": row.get("custom_id"), "error": str(message)}

    def cancel(self, job):
        with Deadline(self.envelope) as deadline:
            status, raw = self._request(deadline, "POST", "/v1/batches/" + urllib.parse.quote(job["batch"], safe="") + "/cancel")
            result = self._json(status, raw)
            if isinstance(result, str):
                if 400 <= status < 500:
                    raise CancelRefused(result.removeprefix("error: "))
                return None  # a server error: the cancel may have been taken
            return result.get("status") if isinstance(result.get("status"), str) else None


class Batches(Runner):
    """#voyage's batch methods over its own record, on the shared runner (batch_runner.py)."""

    def __init__(self, store, provider, send, log, now=time.time):
        super().__init__(store, provider, send, log, now)

    def start(self, argument, caller, route, config):
        max_items, max_usd, price = caps(config)
        # One model, one rate: batch_usd_per_mtok prices the Configuration model, so a batch runs only that model.
        model = config.get("model", "voyage-3.5")
        if not isinstance(model, str) or not re.fullmatch(MODEL_ID, model):
            raise ProxyError("batch-embed needs Configuration model, a model ID (1..128 letters, digits, . _ / -)")
        if argument["model"] is not None and argument["model"] != model:
            return (f"error: batch-embed runs only the Configuration model {model}, the one batch_usd_per_mtok prices; "
                    "nothing was sent")
        texts = argument["texts"]
        if len(texts) > max_items:
            return f"error: batch of {len(texts)} texts is over batch_max_items {max_items}; nothing was sent"
        cost = estimate(texts, price)
        if not cost <= max_usd:
            return f"error: batch estimate {cost:.4f} USD at batch_usd_per_mtok is over batch_max_usd {max_usd:g}; nothing was sent"
        dimension = argument["output_dimension"] or DEFAULT_DIMENSION
        if len(texts) * dimension * FLOAT_BYTES > RESULT_MAX:
            return (f"error: {len(texts)} vectors of {dimension} numbers would not fit one {RESULT_MAX >> 20} MiB result; "
                    "send fewer texts or a smaller output_dimension; nothing was sent")
        params = {"model": model}
        for field in ("input_type", "output_dimension"):
            if argument[field] is not None:
                params[field] = argument[field]
        return super().start(caller, route, model, len(texts), lambda: self.provider.submit(texts, params))

    def due(self, config):
        return super().due(config, ProxyError)


__all__ = ["CONFIG_KEYS", "LOCK_TTL", "Batches", "Voyage", "batch_call", "runner_poll_interval"]
