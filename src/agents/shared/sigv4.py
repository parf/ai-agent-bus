"""AWS Signature Version 4 for the Bedrock hosts of #ai and #bedrock, in the standard library (no botocore).

`authorization(...)` answers the Authorization header for a request whose headers are already chosen; the caller
sends exactly those headers. Pinned to AWS's published signing test suite (test_bedrock.py).
"""
import hashlib
import hmac
import urllib.parse

ALGORITHM = "AWS4-HMAC-SHA256"


def sha256(data):
    return hashlib.sha256(data).hexdigest()


def _hmac(key, text):
    return hmac.new(key, text.encode(), hashlib.sha256).digest()


def canonical_uri(path, encode_twice):
    """The request path as SigV4 signs it. Every AWS service but S3 signs each segment encoded once more than sent:
    a model ID's ':' goes out as %3A and is signed as %253A."""
    if not encode_twice:
        return path or "/"
    return "/".join(urllib.parse.quote(segment, safe="-_.~") for segment in (path or "/").split("/")) or "/"


def canonical_query(query):
    pairs = urllib.parse.parse_qsl(query, keep_blank_values=True)
    encoded = sorted((urllib.parse.quote(k, safe="-_.~"), urllib.parse.quote(v, safe="-_.~")) for k, v in pairs)
    return "&".join(f"{k}={v}" for k, v in encoded)


def canonical_request(method, path, query, headers, payload_hash, encode_twice=True):
    """(the canonical request text, the signed header names) for headers {name: value}."""
    folded = {}
    for name, value in headers.items():
        folded[name.strip().lower()] = " ".join(str(value).strip().split())
    names = sorted(folded)
    text = "\n".join([method, canonical_uri(path, encode_twice), canonical_query(query),
                      "".join(f"{n}:{folded[n]}\n" for n in names), ";".join(names), payload_hash])
    return text, ";".join(names)


def signing_key(secret, date, region, service):
    key = _hmac(("AWS4" + secret).encode(), date)
    for part in (region, service, "aws4_request"):
        key = _hmac(key, part)
    return key


def authorization(method, path, query, headers, payload_hash, *, access_key, secret_key, region, service, amz_date,
                  encode_twice=True):
    """The Authorization header value. `headers` must hold host and x-amz-date (and x-amz-security-token when the
    credentials are temporary): every header given is signed."""
    request, signed = canonical_request(method, path, query, headers, payload_hash, encode_twice)
    scope = f"{amz_date[:8]}/{region}/{service}/aws4_request"
    to_sign = "\n".join([ALGORITHM, amz_date, scope, sha256(request.encode())])
    signature = hmac.new(signing_key(secret_key, amz_date[:8], region, service), to_sign.encode(), hashlib.sha256).hexdigest()
    return f"{ALGORITHM} Credential={access_key}/{scope}, SignedHeaders={signed}, Signature={signature}"
