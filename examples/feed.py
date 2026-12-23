"""Collect one approved JSON feed page or process one extraction. Python 3.10+."""
import argparse
import hashlib
import json
import os
from urllib import parse, request


class NoRedirect(request.HTTPRedirectHandler):
    def redirect_request(self, *args):
        raise ValueError("Redirects require separate source approval")


def read(url, data=None, identity=None, run=""):
    parts = parse.urlsplit(url)
    loopback = parts.hostname in ("127.0.0.1", "localhost", "::1")
    if parts.username or parts.password or not parts.hostname or parts.fragment:
        raise ValueError("Invalid endpoint")
    if parts.scheme != "https" and not (parts.scheme == "http" and loopback):
        raise ValueError("Use HTTPS or a local test endpoint")
    req = request.Request(url)
    if identity:
        req.data = json.dumps(data, sort_keys=True, separators=(",", ":")).encode()
        req.add_header("Content-Type", "application/json")
        req.add_header("Authorization", "Bearer " + os.environ[identity])
        req.add_header("Idempotency-Key", hashlib.sha256(run.encode() + req.data).hexdigest())
    with request.build_opener(NoRedirect).open(req, timeout=10) as res:
        raw = res.read(1048577)
    if len(raw) > 1048576:
        raise ValueError("Split the page before resuming")
    return json.loads(raw)


def call(path, identity, data, run):
    base = os.environ.get("FQ_URL", "http://127.0.0.1:8077").rstrip("/")
    return read(base + "/v1/" + path, data, identity, run)


def collect(watch, source, run):
    lease = call("leases", "FQ_COLLECTOR", {"watch_id": watch}, run)
    cursor = lease["resume_from"]
    if parse.urlsplit(source).query:
        raise ValueError("Use a feed base URL without a query")
    # Only the source cursor leaves the system. Do not forward our credentials.
    page = read(source + "?" + parse.urlencode({"cursor": cursor}))
    if not isinstance(page["items"], list) or page.get("complete") is not True:
        raise ValueError("Incomplete source page")
    data = {k: lease[k] for k in ("lease_id", "generation", "checkpoint_version")}
    data.update({"watch_id": watch, "items": page["items"], "parsed": True,
                 "from": cursor, "next": page["next"]})
    return call("ingest-batches", "FQ_COLLECTOR", data, run)


def extract(watch, run):
    task = call("extractions/claim", "FQ_EXTRACTOR", {"watch_id": watch}, run)
    if task.get("status") == "empty":
        return task
    key = task["extraction_id"]
    return call("extractions/" + key + "/results", "FQ_EXTRACTOR",
                {"generation": task["generation"], "status": "done",
                 "locator": "feed item " + key}, run)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=["collect", "extract"])
    parser.add_argument("watch")
    parser.add_argument("run", help="Unique operation ID, reused on retry")
    args = parser.parse_args()
    if args.action == "collect":
        print(json.dumps(collect(args.watch, os.environ["FQ_SOURCE"], args.run)))
    else:
        print(json.dumps(extract(args.watch, args.run)))
