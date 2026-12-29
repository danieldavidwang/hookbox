# HookBox

HookBox is a local-first webhook debugging tool for capturing, inspecting, and replaying HTTP webhook requests.

The project is being built incrementally to explore practical backend concepts such as HTTP request handling, concurrency, persistence, serialization, retries, and webhook reliability.

## Current Features

- Starts a local HTTP server on port 8080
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

**Local use only.** Management requires a loopback Host and checks browser cross-origin requests. There is no authentication. Any local process can inspect or replay captures. Keep the database private and do not expose this listener through a tunnel. Replays can repeat side effects.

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
