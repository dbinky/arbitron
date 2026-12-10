#!/usr/bin/env python3
"""A scripted stand-in for dev's API, for the promote-prod.sh dry-run tests.

    fake-dev-api.py <port> <dir>

Every request is appended to <dir>/requests as "METHOD path". Answers come
from <dir>/routes.json, read on every request: {"METHOD path": answer}, where
path includes the query string. An answer is {"code": n, "body": json} or a
list of them, served in order and the last one repeated. Unknown routes get
404. An answer with "raw" (a string) sends those bytes instead of JSON.
Prints "ready" once listening.
"""
import http.server
import json
import os
import sys

port, d = int(sys.argv[1]), sys.argv[2]
served = {}


class H(http.server.BaseHTTPRequestHandler):
    def log_message(self, *a):
        pass

    def answer(self):
        n = int(self.headers.get("Content-Length") or 0)
        body = self.rfile.read(n) if n else b""
        key = f"{self.command} {self.path}"
        with open(os.path.join(d, "requests"), "a") as log:
            log.write(key + "\n")
        if body:
            with open(os.path.join(d, "bodies"), "ab") as log:
                log.write(key.encode() + b" " + body + b"\n")
        try:
            with open(os.path.join(d, "routes.json")) as f:
                routes = json.load(f)
        except (OSError, ValueError):
            routes = {}
        a = routes.get(key)
        if isinstance(a, list):
            i = served.get(key, 0)
            served[key] = i + 1
            a = a[min(i, len(a) - 1)]
        if a is None:
            a = {"code": 404, "body": {"code": "NOT_FOUND"}}
        out = a["raw"].encode() if "raw" in a else json.dumps(a.get("body", {})).encode()
        self.send_response(a.get("code", 200))
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(out)))
        self.end_headers()
        self.wfile.write(out)

    do_GET = do_POST = do_PUT = do_DELETE = answer


s = http.server.HTTPServer(("127.0.0.1", port), H)
print("ready", flush=True)
s.serve_forever()
