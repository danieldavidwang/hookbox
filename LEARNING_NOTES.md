# Hookbox Project Notes

> The first pages are the original project sketch. For runnable commands at the latest milestone see [README](README.md). Colors follow the PDF in Markdown readers that allow inline CSS. GitHub may hide background colors.

**Problem:** Suppose you build a website that processes payments using Stripe.

Your application might look roughly like:

```text
Your Website  ────────►  Stripe
                        "charge $20"
```

Your server sends Stripe an HTTP request:

<pre style="background-color:#ffe599;color:#111"><code>&lt;/http&gt;
POST /payments
{
    "amount": 20
}</code></pre>

Stripe responds:

<pre style="background-color:#ead1dc;color:#111"><code>&lt;/json&gt;
{
    "payment_id": "abc123",
    "status": "processing"
}</code></pre>

But there is a problem.

Maybe processing the payment takes a few seconds.

Your application needs to eventually learn:

"Payment abc123 succeeded."

How does Stripe tell you?

## <u>One solution: keep asking Stripe</u>

Your server could do this:

<pre style="background-color:#b4a7d6;color:#111"><code>Your Server ───► Stripe
                    done?

Your Server ───► Stripe
                    done?</code></pre>

Every few seconds:

<pre style="background-color:#ffe599;color:#111"><code>&lt;/http&gt;
GET /payments/abc123</code></pre>

Stripe:

<pre style="background-color:#ead1dc;color:#111"><code>&lt;/json&gt;
{
    "status": "processing"
}</code></pre>

Then again. Then again. And again…

Eventually:

<pre style="background-color:#ead1dc;color:#111"><code>&lt;/json&gt;
{
    "status": "completed"
}</code></pre>

This is called **polling**. It works, but every check costs a round trip.

If nothing has happened, we're constantly sending useless requests.

## <u>Webhooks *reverse* this</u>

Instead, we tell Stripe:

"When something happens, YOU contact ME."

For example, your application has: https://myapp.com/webhooks/stripe

Stripe remembers that URL.

When the payment succeeds:

<pre style="background-color:#b6d7a8;color:#111"><code>                              payment succeeds
                                            │
                                           ▼
Stripe ─────────────────────────► Your Server
                            POST /webhooks/stripe</code></pre>

Stripe might send:

<pre style="background-color:#ffe599;color:#111"><code>&lt;/http&gt;
POST /webhooks/stripe
Content-Type: application/json
Stripe-Signature: abcxyz...
&lt;/json&gt;
{
    "type": "payment.succeeded",
    "payment_id": "abc123",
    "amount": 20
}</code></pre>

That HTTP request **is the** **webhook**.

API versus Webhook

An **API request** usually means:

<pre style="background-color:#ffffff;color:#111"><code>YOU want information
You ─────────► Server
"give me user 123"</code></pre>

For example:

<pre style="background-color:#ffe599;color:#111"><code>&lt;/http&gt;
GET /users/123</code></pre>

A **webhook** is usually:

<pre style="background-color:#ffffff;color:#111"><code>THEY have information for YOU
Server ─────────► You
"user 123 just bought something"</code></pre>

So think:

API

You ask:

"Did something happen?"

Webhook

They tell you:

"Something happened."

## <u>*Definition*: A webhook is an HTTP request that one application automatically sends another application when an event happens.</u>

Examples of webhooks you’ve likely encountered:

<table style="background-color:#a4c2f4;color:#111"><tr><td align="center">Stripe payment<br> ↓<br>webhook<br> ↓<br>Your backend</td><td align="center">GitHub pull request<br>    ↓<br>    webhook<br>    ↓<br>      CI/CD system</td><td align="center">Shopify order created<br>      ↓<br>    webhook<br>      ↓<br>Warehouse system</td><td align="center">Twilio incoming SMS<br>      ↓<br>    webhook<br>      ↓<br>Your application</td></tr></table>

## <u>This is where the project “Hookbox” comes in</u>

Instead of sending a webhook directly to an unfinished application:

Stripe ──────────► your buggy server

you can send it to:

Stripe ──────────► Hookbox

Hookbox says:

"I received something. Here's EXACTLY what I got."

This early CLI sketch illustrates the goal. Follow the [README](README.md) for the commands available today.

```text
$ hookbox listen 8080
Listening on http://localhost:8080
──────────────────────────────────
Webhook #17
POST /webhook
Received: 11:53:41.382
Headers:
Content-Type: application/json
X-Event-ID: 19283

Body:
{
    "event": "payment.completed",
    "amount": 2000
}
──────────────────────────────────
```

Now you can actually see what's happening.

<a name="capture"></a>

## <u>Project Steps</u>

1. **HTTP receiver** — understand what HTTP requests actually look like and build a server that accepts them.
2. **CLI** — make <code style="color:#188038">hookbox listen 8080</code> behave like a real developer tool.
3. **Request capture** — save method, path, headers, query parameters, body and timestamps.
4. **SQLite persistence** — learn how backend applications persist structured information.

In this handler:

<pre style="background-color:#c9daf8;color:#111"><code>&lt;/Go&gt;
func handleRequest(w http.ResponseWriter, r *http.Request) {</code></pre>

there are two important objects:

- r = request coming INTO our server

- w = response going OUT from our server

Consider the following HTTP request:

<pre style="background-color:#fff2cc;color:#111"><code>curl -X POST "http://localhost:8080/payment?user=123&amp;test=true" \
  -H "Content-Type: application/json" \
  -H "X-Event-ID: abc123" \
  -d '{"event":"payment.succeeded","amount":2000}'</code></pre>

<code style="color:#188038">r</code> represents the **entire incoming HTTP request**.

The query parameters, method, headers, and path are very easy to retrieve:

- Method:
  - POST,
  - r.Method
- Path:
  - /payment
  - r.URL.Path
- Query Parameters:
  - user=123
  - test=true
  - r.URL.Query()
- Headers:
  - Content-Type: application/json
  - X-Event-ID: abc123
  - r.Header

**The request body is different.** Unlike the method, path, query parameters, and headers, the body is not

provided to us as an already-created string. HTTP request bodies may be large, so Go exposes the body as a stream through:

<pre style="background-color:#c9daf8;color:#111"><code>&lt;/Go&gt;
r.Body</code></pre>

<code style="color:#188038">r.Body</code> implements <code style="color:#188038">io.ReadCloser</code>, so instead of already having something like:

<pre style="background-color:#c9daf8;color:#111"><code>&lt;/Go&gt;
r.Body == `{"event":"payment.succeeded","amount":2000}`</code></pre>

you get a **reader** that you consume to obtain the bytes. Therefore, if HookBox wants to inspect, log, or echo the webhook payload, we first need to read the bytes from r.Body.

Think of <code style="color:#188038">r.Body</code> somewhat like a **cursor moving through data.**

<pre style="background-color:#ffffff;color:#111"><code>r.Body
  ↓
{"event":"payment.succeeded","amount":2000}
 ^
cursor starts here

io.ReadAll(r.Body)

{"event":"payment.succeeded","amount":2000}
                                            ^
                                            cursor ends here</code></pre>

Up until this point we are able to receive the entire HTTP request, process it, and print it out. The current model however is as follows:

<pre style="background-color:#a4c2f4;color:#111"><code>Request arrives
 ↓
Print Information
 ↓
Request disappears</code></pre>

But we actually want persistence:

<pre style="background-color:#a4c2f4;color:#111"><code>Request arrives
 ↓
Extract Information
 ↓
Assign ID
 ↓
Store in Memory</code></pre>

So later we can support: hookbox list, hookbox inspect 3, hookbox replay 3.

**Define:** **<code style="color:#188038">http.Request</code>** **as the live current request currently being** **handled. Our** **<code style="color:#188038">CapturedRequest</code>** **is Hookbox’s saved representation of that request.**

## <u>What happens if two payments arrive at the same time?</u>

Suppose you’re looking at payment #17. You want to know which two tags Stripe sent. You don’t need a connection to Stripe anymore. You just need the data.

<pre style="background-color:#a4c2f4;color:#111"><code>POST /payment?tag=a&amp;tag=b  ──►  handleRequest  ──►  CapturedRequest
                                                    Query["tag"] = ["a","b"]</code></pre>

In main.go we read the body once. In store.go we give those bytes a home in Body []byte. A struct groups related values. Here one value represents one visit, including ReceivedAt, the time OUR server saw it. That can be quite different from the time someone paid.

Why call r.Header.Clone()? Assigning a Go map copies a reference to the same underlying data. Even copying the map entries by hand can leave two slices pointing at the same header values. Clone gives our snapshot its own copies.

Now let’s go back to the version just before SQLite (14fe4c6). We had a slice called capturedRequests. A slice is a view over an array that can grow via append. We also had an integer called nextID starting at 1. Easy enough. What could go wrong?

<pre style="background-color:#a4c2f4;color:#111"><code>Handler A reads 17    Handler B reads 17
A stores payment 17   B stores payment 17
GET /requests/17  ──►  Which payment?</code></pre>

Go can run handlers concurrently. A goroutine is a function execution scheduled by Go. Two goroutines can make progress in overlapping time, even on one CPU. When they access the same memory without synchronization and at least one writes, we can have a data race.

A mutex is a lock. Only one goroutine can hold it at a time. Here’s the important part of the old storeRequest.

<pre style="background-color:#c9daf8;color:#111"><code>&lt;/Go&gt;
mu.Lock()
defer mu.Unlock()
captured.ID = nextID
nextID++
capturedRequests = append(capturedRequests, captured)</code></pre>

defer schedules a call for when this function exits, even on an early return. We keep assigning the number AND adding to the slice inside the lock. Readers took the same lock. getRequests copied the slice before releasing it. That copy still shared nested data, so we had to treat stored headers and bytes as read-only.

## <u>How do I find one payment?</u>

Imagine printing every body just to find out which request arrived at noon. Instead we give the same payment two representations, meaning two ways to describe it to a client.

<pre style="background-color:#a4c2f4;color:#111"><code>GET /requests     ──►  handleListRequests  ──►  []RequestSummary
GET /requests/17  ──►  handleGetRequest    ──►  RequestDetail</code></pre>

A summary has ID, method, path and time. A detail adds query, headers and body. The old getRequest walked the slice until it found a matching ID. Its second return value was a bool. A perfectly real payment with an empty body still counted as found.

Serialization means turning a value into data that can travel over a connection. json.NewEncoder(w).Encode(summaries) writes JSON directly to the HTTP response. The struct tag on ID tells Go to spell it “id”. Here’s what part of a detail might look like.

<pre style="background-color:#c9daf8;color:#111"><code>&lt;/json&gt;
{"id":17,"query":{"tag":["a","b"]},"body":"hello"}</code></pre>

Why convert the bytes to a string? Go normally represents []byte as base64 in JSON, an encoding that uses printable characters for binary data. A string makes text easy to read. Invalid UTF-8 bytes can turn into replacement characters. Keep that in mind when we replay a payment.

Try GET /requests/hello and GET /requests/999 on a fresh database. strconv.Atoi can’t turn hello into an integer (400). We can look up 999 just fine, but there’s no such row (404). A broken database is a third possibility (500).

<a name="storage"></a>

## <u>Where did payment #17 go when I restarted Go?</u>

A lock protected our slice from overlapping handlers. It didn’t save a single byte when we quit the program. SQLite gives us a database in a file. The database engine runs inside our program.

<pre style="background-color:#a4c2f4;color:#111"><code>Before   handler  ──►  slice  ──►  gone on exit
After    handler  ──►  storeRequest  ──►  hookbox.db
Restart  handler  ◄──  getRequest    ◄──  same file</code></pre>

Look at initDatabase in database.go. A schema describes the shape of our data. CREATE TABLE IF NOT EXISTS creates that shape the first time. Here are some columns from the original requests table.

<pre style="background-color:#c9daf8;color:#111"><code>&lt;/SQL&gt;
id INTEGER PRIMARY KEY,
method TEXT NOT NULL,
path TEXT NOT NULL,
query TEXT NOT NULL,
headers TEXT NOT NULL,
body BLOB NOT NULL,
received_at TEXT NOT NULL</code></pre>

A primary key uniquely identifies a row. In this SQLite table INTEGER PRIMARY KEY names the internal row ID. We leave it out of INSERT and ask the result for LastInsertId(). Asking for the largest ID in a separate query would give another handler time to sneak in.

TEXT holds strings. json.Marshal turns query and headers into JSON before storage. decodeRequest uses json.Unmarshal to rebuild the maps and time.Parse to read the RFC3339Nano timestamp. A BLOB is a sequence of bytes. Even 0xff survives. An empty slice means zero bytes, whereas SQL NULL means no value. That’s why storeRequest replaces a nil body.

Suppose the path contains an apostrophe. Building SQL by pasting that path between quotes could change the meaning of the command. A parameterized query gives the database instructions and values separately.

<pre style="background-color:#c9daf8;color:#111"><code>&lt;/Go&gt;
db.QueryRow("SELECT method FROM requests WHERE id = ?", id).Scan(&amp;method)</code></pre>

Scan puts the result in the variable whose address we passed with &. The real getRequest reads several columns. It checks errors.Is(err, sql.ErrNoRows) and returns a request, a found flag and an error. Propagating an error means handing it back to the caller so the HTTP handler can decide what to tell the client.

sql.Open gives us a pool, an object that manages reusable database connections. Ping checks that we can actually connect. SetMaxOpenConns(1) makes other operations wait their turn. SQLite has one writer at a time. This simple choice also makes readers wait. busy_timeout(5000) lets SQLite wait up to five seconds for certain lock conflicts with another connection.

Think about what would happen if you started a second query while still holding the only connection. For multiple rows we use Next to advance, Scan to copy, Err to check how iteration ended and defer rows.Close() to release resources on early returns. We close the pool when we’re done with the database.

## <u>Did we really save anything?</u>

Reading a value back from a still-running process isn’t a convincing restart test. Look at TestRequestsPersistAfterReopen in store_test.go.

<pre style="background-color:#a4c2f4;color:#111"><code>temporary directory  ──►  insert  ──►  close  ──►  reopen SAME path  ──►  compare
go test -v -run 'TestStoreRequest|TestRequestsPersistAfterReopen|TestGetRequest' .</code></pre>

t.TempDir gives each test its own directory and cleans it up. The tests check binary bytes, repeated values, a missing ID and the next generated ID. Run go test -race ./... as well. The race detector can catch conflicting accesses that actually happen during a run. A passing run can’t cover every possible ordering.

## <u>Can you predict what happens?</u>

If we locked only nextID++, what could two handlers still do to the slice?

Why could a JSON detail look different from the bytes SQLite stored?

What would a restart test accidentally measure if it opened a different directory?

If the database is locked, why would a 404 send you looking in the wrong place?

<a name="replay"></a>

## <u>1. I fixed my handler. Can Stripe send that exact payment again?</u>

Suppose a payment went through but your handler crashed on the second tag. You fix the loop. Do you really want to charge another card to see if it works?

Replay means making a NEW HTTP request from the data we saved. This time HookBox plays two roles. It’s a server when you ask for #17. A moment later it’s a client, the program initiating a connection to your handler.

<pre style="background-color:#a4c2f4;color:#111"><code>Before   Stripe ──► HookBox ──► SQLite ──► your screen
Now      POST /requests/17/replay ──► getRequest(17)
                                             ↓
         your local handler ◄── deliver ◄── snapshot
                    ↓
         status + body + elapsed_ms ──► you</code></pre>

## <u>Did we actually save enough information?</u>

Try writing these two targets as a map. The request target is the part after the method in the first line of a typical HTTP request.

<pre style="background-color:#ffe599;color:#111"><code>&lt;/http&gt;
POST /pay%2Ftest?x=a&amp;y=%20&amp;x=b HTTP/1.1
POST /pay/test?x=a&amp;x=b&amp;y=+ HTTP/1.1</code></pre>

Both can give us the same decoded path and query. A map can keep both x values and still lose where y occurred. A migration is a change to an existing database’s structure. In database.go we check pragma_table_info and add a column only if it’s missing.

<pre style="background-color:#b6d7a8;color:#111"><code>&lt;/SQL&gt;
ALTER TABLE requests ADD COLUMN target TEXT NOT NULL DEFAULT ''</code></pre>

Old rows get an empty string. In replay.go, target falls back to escaping Path and encoding Query for those rows. We can’t recover the original spelling. For new rows main.go saves r.URL.RequestURI(). Supply just an origin (scheme, host and port) to reuse the path. Supply /webhook to replace it. Either way the captured query travels with it.

## <u>Why can’t we just copy the whole request?</u>

A hop is one connection along a journey. A hop-by-hop header describes that connection. For example, Connection can name other headers that apply only to this hop. The next connection needs its own framing, host and credentials. replayHeaders copies a short list of useful fields such as Content-Type, drops fields named by Connection and leaves cookies and signatures behind. Review query values and payloads yourself. Either can contain secrets.

<pre style="background-color:#c9daf8;color:#111"><code>&lt;/Go&gt;
req, err := http.NewRequestWithContext(ctx, c.Method, target, bytes.NewReader(c.Body))</code></pre>

bytes.NewReader gives us a fresh cursor over the original BLOB. The context carries a cancellation signal from the caller. If you close the connection while we’re waiting, Go can stop the outbound operation. That can’t undo work already done by the receiver.

Loopback means a network address for this machine. Letting strangers pick arbitrary URLs could turn our server into a way to contact private services. localDial checks again at connection time and pins localhost to 127.0.0.1. No environment proxy gets to choose another route. We block the listener port and mark replays so a second HookBox can reject them. A redirect is a response asking a client to go somewhere else. We return it without following it.

Why check the incoming request too? A page open in your browser can try sending a POST to localhost. An origin is the combination of scheme, host and port. In routes, Go’s CrossOriginProtection checks browser signals such as Sec-Fetch-Site and Origin. We also require a loopback Host for management. These checks don’t identify a user. A local program can still replay. The capture handler echoes text with nosniff so a captured HTML page won’t run scripts as HookBox.

## <u>What if my handler sends a 2 GB response?</u>

<pre style="background-color:#c9daf8;color:#111"><code>&lt;/Go&gt;
b, err := io.ReadAll(io.LimitReader(resp.Body, int64(o.MaxBytes)+1))</code></pre>

Reading one extra byte distinguishes exactly full from too long. We return at most 65,536 source bytes by default and close the response. The five-second default timeout also bounds a server that sends one byte and goes silent. These are independent limits.

Try this with the server running and a test receiver on port 3000. Substitute an ID you actually captured. Commands here describe this branch. This milestone has no authentication.

<pre style="background-color:#fff2cc;color:#111"><code>curl -X POST localhost:8080/requests/17/replay -d '{"to":"http://localhost:3000/webhook"}'
go test -v -run 'TestReplay|TestLegacyMigration' .</code></pre>

TestReplayHTTP brings up two temporary servers. The second checks a PATCH with a byte that can’t survive a JSON text round trip. It returns a 307 redirect with five bytes. A limit of three should give “hel” and truncated=true. The management call succeeds even though the destination returned 307. TestLegacyMigration reopens a populated old schema twice.

## <u>Before moving on</u>

Could we tell which of those two targets arrived if we had only stored the decoded query and path?

How could following a redirect defeat a destination check?

Why might a receiver report an invalid signature even when its body bytes match?

If the client timed out after the handler charged a card, what can we safely conclude?

<a name="retries"></a>

## <u>2. Did my payment fail or did I just miss the answer?</u>

Imagine your handler credits a customer $20. Right before it sends HTTP 200 the connection closes. You’re looking at a failed delivery. Would you try again?

<pre style="background-color:#a4c2f4;color:#111"><code>Attempt 1  ──►  add $20  ──►  connection closes
Attempt 2  ──►  add $20  ──►  200
Customer now has $40</code></pre>

That’s **duplicate delivery**. An operation is **idempotent** if repeating it has the same intended effect as doing it once. “Set this order to paid” can be idempotent. “Increment the balance” generally isn’t.

What if we remembered the event? Suppose the provider gives the payment a stable event ID, evt_17. A unique constraint is a database rule that prevents two rows from claiming the same value. A receiver could try the following inside a transaction, a unit of work whose changes succeed or roll back together.

<pre style="background-color:#b6d7a8;color:#111"><code>&lt;/SQL&gt;
INSERT INTO processed_events(event_id) VALUES (?)
ON CONFLICT(event_id) DO NOTHING</code></pre>

Check how many rows were inserted. Only credit the account if we inserted one. Commit both changes together. This example belongs in the receiving application. HookBox can’t enforce it across an HTTP connection. If the credit happens at a separate payment service, you also need that service to recognize a stable idempotency key. A local transaction can’t undo a remote charge.

## <u>Which failures might fix themselves?</u>

A **transient failure** may disappear by itself. Your server is restarting and its port refuses connections. A **permanent failure** needs a change, like correcting a bad password. These are predictions. Even a 500 might be the same bug every time.

<pre style="background-color:#a4c2f4;color:#111"><code>Before   SQLite ──► deliver once ──► result
Now      SQLite ──► retryPolicy.run ──► deliver ──► done?
                         ▲                          │
                         └──── waitRetry ◄──────────┘</code></pre>

In replay.go, handleReplay reads the snapshot once through its caller, handleGetRequest. It passes run a function that calls deliver. That little function remembers the snapshot and destination. Go calls this a closure. Every call builds a fresh request reader, so attempt two won’t start at the end of attempt one’s body. We don’t hold the SQLite connection while the receiver works.

In retry.go, retryable considers the HTTP status first. A 401 stops. A 503 can retry. Even a broken response body after a 200 doesn’t trigger another delivery here. Without a status we recognize timeouts and selected connection errors. errors.Is can find a cause wrapped inside another error. errors.As lets us ask whether a wrapped error implements net.Error and inspect Timeout().

## <u>Why wait longer every time?</u>

Suppose 500 requests fail at noon. Trying immediately adds 500 more requests to a struggling service. **Exponential backoff** multiplies the waiting time by a constant each round. **Jitter** is a randomized adjustment so everyone doesn’t wake up together.

<pre style="background-color:#c9daf8;color:#111"><code>&lt;/Go&gt;
ceiling := min(time.Duration(p.InitialMS)*time.Millisecond&lt;&lt;(n-1), limit)
delay := ceiling/2 + rand.N(ceiling/2+1)</code></pre>

Shifting left by one doubles an integer. min stops the doubling at our cap. rand.N chooses a value starting at zero and excluding its argument. Adding one lets the delay land exactly on the ceiling. Here’s an example with initial_ms=100 and max_delay_ms=300.

<pre style="background-color:#fff2cc;color:#111"><code>Attempt    Receiver     Wait before next send
   1         503        50–100 ms
   2         503       100–200 ms
   3         429       150–300 ms
   4         201       done</code></pre>

Now change just one thing. The third response says the receiver is too busy and asks for a two-second pause.

<pre style="background-color:#ffe599;color:#111"><code>&lt;/http&gt;
HTTP/1.1 429 Too Many Requests
Retry-After: 2</code></pre>

Two seconds is longer than our 300 ms cap. We return the 429 and stop after attempt three. Retrying in 300 ms would ignore the receiver. Retry-After can also contain an HTTP date. delay compares that date with the time it was given. An invalid date falls back to ordinary backoff.

## <u>What if I close the terminal?</u>

The timeout_ms option limits a single delivery. The caller’s context covers the whole operation. Think of that context as a shared cancellation signal. waitRetry uses select to wait for whichever channel is ready first.

<pre style="background-color:#c9daf8;color:#111"><code>&lt;/Go&gt;
select {
case &lt;-ctx.Done():
    return ctx.Err()
case &lt;-timer.C:
    return nil
}</code></pre>

If the caller disconnects during the pause, we can stop waiting. If both channels become ready together, Go may choose either. That’s why run also checks the context before each send. This is a synchronous loop. Closing HookBox loses pending work. A durable queue would need stored jobs, a way for workers to claim them and a recovery rule for crashes.

## <u>Try it without charging anyone</u>

Use the temporary Python receiver in the README’s retry example. Capture a POST first and substitute its ID below. This receiver deliberately answers 503, 503, 201.

<pre style="background-color:#fff2cc;color:#111"><code>curl -X POST http://127.0.0.1:8080/requests/17/replay -d '{"to":"http://127.0.0.1:3000/webhook","attempts":4,"initial_ms":100,"max_delay_ms":300}'
go test -v -run TestRetry .</code></pre>

The first send counts as attempt one. With no options we send once. The maximum is eight. For the example above expect attempts=3 and status=201. The outer HTTP 200 means HookBox got a response to report. The status inside the JSON came from the receiver. elapsed_ms measures only the final attempt.

TestRetryHTTP checks that each attempt still carries the original body. TestRetryConnectionLoss lets a handler consume the payment and then breaks the connection before a status arrives. It demonstrates why a retry can duplicate work. TestRetryIndependentReplays checks that eight callers can choose different limits for the same capture.

How do we test a long wait quickly? TestRetryDecisions passes a function that just counts waits. TestRetryBudget uses testing/synctest, which gives the test a virtual clock. When all the participating goroutines are blocked, that clock can advance straight to the next timer. Eight attempts with seven 30-second pauses add up to 210 seconds of simulated waiting. TestRetryCancellationDuringBackoff cancels one second into a much longer simulated pause.

## <u>What would you expect?</u>

With attempts=4 and a first response of 401, how many waits should you observe? What changes for 503?

Why might 500 clients still wake up together despite jitter if they all receive the same Retry-After date?

What could go wrong if you save the event ID and crash before recording the credit?

If you cancel while the receiver is already working, which side knows whether the credit happened?
