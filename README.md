# HookBox

HookBox is a local-first webhook debugging tool for capturing, inspecting, and replaying HTTP webhook requests.

**[Read the illustrated HookBox project notes on GitHub](LEARNING_NOTES.md)**

Follow one payment from an incoming HTTP request to a replay that fails twice and succeeds. Each chapter includes diagrams, code examples and questions you can try yourself. No download or setup required.

[Request capture](LEARNING_NOTES.md#capture) · [SQLite storage](LEARNING_NOTES.md#storage) · [Replay](LEARNING_NOTES.md#replay) · [Retry timing](LEARNING_NOTES.md#retries)

> **Local development only.** HookBox stores raw headers, queries and bodies in an unencrypted database. Use synthetic events. Keep the database out of Git and never expose this unauthenticated listener through a tunnel.

## Current Features

- Starts a local HTTP server at `127.0.0.1:8080`
- [Replays](#replay) captured requests to loopback receivers with [optional retries](#retries)
- Accepts arbitrary incoming HTTP requests
- Captures:
  - HTTP method
  - request path
  - query parameters
  - headers
  - request body
  - receive timestamp
- Limits request bodies to 1 MiB
- Assigns each captured request a SQLite-generated ID
- Stores captured requests in a local SQLite database across restarts
- Lists captured requests as lightweight JSON summaries
- Retrieves the full details of a captured request by ID
- Returns appropriate errors for malformed IDs, missing requests, and unsupported methods

## Getting Started

### Requirements

- Go 1.27.1+

### Run HookBox

```bash
go run .
```

HookBox listens on:

```text
http://localhost:8080
```

## Example Workflow

Capture a webhook-like request:

```bash
curl -X POST "http://localhost:8080/payment?test=true" \
  -H "Content-Type: application/json" \
  -H "X-Event-ID: abc123" \
  -d '{"event":"payment.succeeded","amount":2000}'
```

HookBox stores the request and assigns it an ID.

List captured requests:

```bash
curl http://localhost:8080/requests
```

Example response:

```json
[
  {
    "id": 1,
    "method": "POST",
    "path": "/payment",
    "received_at": "2026-09-29T21:00:00Z"
  }
]
```

Inspect the full request:

```bash
curl http://localhost:8080/requests/1
```

The detail response includes the request method, path, query parameters, headers, body, and receive timestamp.

## Current Architecture

```text
Incoming HTTP request
        |
        v
   HTTP handler
        |
        v
CapturedRequest snapshot
        |
        v
   SQLite database
        |
        +----> GET /requests
        |
        +----> GET /requests/{id}
        |
        +----> POST /requests/{id}/replay
                         |
                         v
                    Retry policy ----> Local receiver
                         ^                    |
                         +------ wait --------+  (retryable failures only)
```

The HTTP handlers work with HookBox's own `CapturedRequest` representation rather than keeping the live `http.Request`. This lets the request remain available after the original handler finishes.

## Persistence

Captured requests are stored in `./hookbox.db`, relative to the working directory. HookBox creates the database and requests table on startup if needed.

Restarting HookBox from the same directory preserves captured requests and continues assigning IDs after the existing requests. Starting from another directory uses a separate database.

## Replay

Run a test receiver on loopback, then send a stored request.

```sh
curl -X POST http://127.0.0.1:8080/requests/1/replay \
  -d '{"to":"http://localhost:3000/webhook","timeout_ms":5000,"max_bytes":65536}'
```

Omit the path to reuse the captured path. The original query always travels with the raw body. Legacy databases migrate on startup with best-effort query reconstruction. Only HTTP(S) loopback destinations without credentials, query or fragment are accepted. localhost uses IPv4. No redirects, proxies, CONNECT, TRACE or self-delivery. Headers are allowlisted in replay.go. Review payload and query secrets before sending.

HTTP 200 reports destination status, text body, truncated and elapsed_ms. Transport failures return 502. Limits are 30,000 ms and 1 MiB. HookBox binds to 127.0.0.1 by default. See [project notes](LEARNING_NOTES.md) for the walkthrough.

Management checks the Host header and browser cross-origin signals. Any local process can still inspect or replay captures.

### Try a local receiver

In another terminal run this one-off Python 3 receiver, then capture and replay a POST using the examples above. The receiver prints the target and body, and the replay result should include status 201 and body "received".

```sh
python3 - <<'PY'
from http.server import BaseHTTPRequestHandler, HTTPServer
class Receiver(BaseHTTPRequestHandler):
    def do_POST(self):
        print(self.path, self.rfile.read(int(self.headers.get('Content-Length', 0))))
        self.send_response(201)
        self.end_headers()
        self.wfile.write(b'received')
HTTPServer(('127.0.0.1', 3000), Receiver).handle_request()
PY
```

## Retries

A replay makes **one attempt by default**. Opt in only for test receivers that can safely process duplicates. A timeout can happen after a receiver has already credited an account. Deduplicate a stable event ID in the same transaction as the state change.

### Try two failures followed by success

Start HookBox and [capture a POST](#example-workflow). Run this Python 3 example in another terminal with port 3000 free. It exits after three requests.

```sh
python3 - <<'PY'
from http.server import BaseHTTPRequestHandler, HTTPServer

statuses = iter([503, 503, 201])

class Receiver(BaseHTTPRequestHandler):
    def do_POST(self):
        self.rfile.read(int(self.headers.get('Content-Length', 0)))
        status = next(statuses)
        self.send_response(status)
        self.end_headers()
        self.wfile.write(b'received' if status == 201 else b'busy')

with HTTPServer(('127.0.0.1', 3000), Receiver) as server:
    for _ in range(3):
        server.handle_request()
PY
```

Replace `1` with the captured POST's ID.

```sh
curl -X POST http://127.0.0.1:8080/requests/1/replay \
  -H 'Content-Type: application/json' \
  -d '{"to":"http://127.0.0.1:3000/webhook","attempts":4,"initial_ms":100,"max_delay_ms":300}'
```

| Send | Receiver status | What HookBox does |
| --- | --- | --- |
| 1 | 503 | Waits 50–100 ms |
| 2 | 503 | Waits 100–200 ms |
| 3 | 201 | Returns `attempts: 3`, `status: 201` and body `received` |

The management endpoint returns HTTP 200 when the final receiver response is available, even for a destination error like 503. Inspect the JSON `status`. An exhausted transport failure returns HTTP 502. `elapsed_ms` measures the final attempt only.

### Policy options

| JSON field | Default | Allowed values |
| --- | ---: | --- |
| `attempts` | 1 | 1–8 including the first send |
| `initial_ms` | 250 | 1 through `max_delay_ms` |
| `max_delay_ms` | 5000 | `initial_ms` through 30000 |
| `timeout_ms` | 5000 | 1–30000 per attempt |

Zero selects the default. Invalid settings return 400 before delivery. For each retry the delay ceiling doubles up to the cap. HookBox randomly chooses a wait in the upper half of that window. A valid `Retry-After` in seconds or HTTP date sets a minimum. If it exceeds the cap, retries stop.

HTTP 408, 425, 429, 500, 502, 503 and 504 qualify, as do timeouts and selected connection errors before a status arrives. Other statuses stop the loop. Disconnecting cancels pending waits and signals the active request. This synchronous policy has no durable queue. At maximum settings, eight 30-second attempts plus seven 30-second waits budget 450 seconds before overhead.

Run `go test -v -run TestRetry .` to exercise these cases without a separate receiver.
