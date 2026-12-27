"""A small service with a fault on purpose. The first word of its version names it."""

import os
import sys
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from itertools import count
from threading import Lock

VERSION = os.environ.get("APP_VERSION", "good-1")
FAULT = VERSION.split("-")[0]
BUCKETS = (0.1, 0.25, 0.5, 1, 2.5)
number, lock, times, statuses = count(), Lock(), [], {"200": 0, "500": 0}


def metrics():
    with lock:
        lines = [f'app_info{{version="{VERSION}"}} 1']
        lines += [f'http_requests_total{{method="GET",path="/",status="{s}"}} {n}' for s, n in statuses.items() if n]
        name = "http_request_duration_seconds"
        for b in BUCKETS:
            lines.append(f'{name}_bucket{{method="GET",path="/",le="{b}"}} {sum(t <= b for t in times)}')
        lines.append(f'{name}_bucket{{method="GET",path="/",le="+Inf"}} {len(times)}')
        return "\n".join(lines) + "\n"


class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path == "/healthz":
            self.answer(200, "ok")
        elif self.path == "/metrics":
            self.answer(200, metrics())
        else:
            if FAULT == "hangs":
                time.sleep(3600)
            time.sleep(0.8 if FAULT == "slow" else 0.01)
            status = 500 if FAULT == "errors" and next(number) % 5 < 2 else 200
            with lock:
                times.append(0.8 if FAULT == "slow" else 0.01)
                statuses[str(status)] += 1
            self.answer(status, VERSION)

    def answer(self, status, text):
        self.send_response(status)
        self.send_header("Content-Type", "text/plain; version=0.0.4")
        self.end_headers()
        self.wfile.write(text.encode())

    def log_message(self, *_):
        pass


if FAULT == "crash":
    sys.exit("broken on purpose")
ThreadingHTTPServer(("", 8000), Handler).serve_forever()
