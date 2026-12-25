# httpbounds

An HTTP client that puts explicit bounds on every phase of a request: **time** (`Client.Timeout`, `Transport.ResponseHeaderTimeout`, `context`), **memory** (`io.LimitReader`), and **hops** (`CheckRedirect`), plus status-code checking.

## Run

```sh
go run ./network/httpbounds
```

Verified output:

```text
--- /slow-headers ---
err: Get "http://127.0.0.1:59076/slow-headers": net/http: timeout awaiting response headers
--- /stream ---
got: chunk 0
got: chunk 1
got: chunk 2
got: chunk 3
got: chunk 4
stream end: <nil>
--- /huge ---
truncated: exceeded 1024 byte limit
--- /redirect ---
status=302 location=/target
```

## Mental model: the pipeline and two-part response

Every HTTP call moves through distinct phases:

```text
Dial → TLS (HTTPS only) → WriteReq → WaitHeaders → ReadBody
```

On the wire, the server's response arrives in **two parts** separated by a blank line (`\r\n\r\n`):

```text
HTTP/1.1 200 OK\r\n              ← Part 1: status line + headers
Content-Type: text/plain\r\n       client.Do() blocks until this finishes
\r\n                             ← blank line: client.Do() returns (resp, nil) RIGHT HERE
chunk 0\n                        ← Part 2: response body
chunk 1\n                          still on the wire until your code reads resp.Body
```

`http.DefaultClient` (`http.Get` / `http.Post`) sets `Timeout: 0` (waits forever), reads unbounded bodies if you call `io.ReadAll`, and follows up to 10 redirects automatically. Production clients bound each dimension explicitly.

## Time bounds: `Client.Timeout` vs. `ResponseHeaderTimeout` + `context`

### The trap: `Client.Timeout` kills healthy streams

`Client.Timeout` starts a single wall-clock timer before `Dial` and **does not stop until `resp.Body` reaches `io.EOF`** (or is closed).

With `client := &http.Client{Timeout: 200 * time.Millisecond}`:

- `/slow-headers` (sleeps `300ms` before writing) fails during Part 1:
  `context deadline exceeded (Client.Timeout exceeded while awaiting headers)`
- `/stream` (writes headers immediately, then flushes 5 chunks over `500ms`) succeeds at `client.Get`, **but the same `200ms` timer keeps ticking while `bufio.Scanner` reads the body** and kills it mid-stream around chunk 2:
  `context deadline exceeded (Client.Timeout or context cancellation while reading body)`

### The fix: guard Part 1 on `Transport`, control Part 2 with `context`

```go
tr := http.DefaultTransport.(*http.Transport).Clone()
tr.ResponseHeaderTimeout = 200 * time.Millisecond // guards Part 1 only
client := &http.Client{Transport: tr}             // Timeout: 0 leaves healthy streams alive
```

- `ResponseHeaderTimeout` aborts `/slow-headers` at `200ms` (`net/http: timeout awaiting response headers`), then **stops ticking the instant headers arrive**.
- `/stream` runs with `http.NewRequestWithContext(ctx, ...)` and `context.WithCancel`. All 5 chunks (`500ms` total) complete cleanly (`stream end: <nil>`), and calling `cancel()` anytime immediately aborts `resp.Body.Read()` with `context canceled`.
- **Which deadline wins:** if both `Client.Timeout` and a request `context` have deadlines, whichever expires first aborts the request.
- **Rule of thumb:** use `Client.Timeout` (or per-request `context.WithTimeout`) for short RPCs; leave `Client.Timeout: 0` + `ResponseHeaderTimeout` + `context.WithCancel` for streams and large downloads.
- **TLS phase:** on `https://` URLs, `Transport.TLSHandshakeTimeout` caps just the TLS handshake right after TCP `Dial` (`10s` by default when you `.Clone()` `DefaultTransport`).

## Memory and status-code bounds (`/huge`)

```go
// HTTP 4xx/5xx is NOT a Go error — always check StatusCode yourself.
if resp.StatusCode != http.StatusOK {
	fmt.Println("unexpected status:", resp.Status)
}
// Read at most maxBytes+1 so we can distinguish "exactly 1024 bytes"
// from "truncated: server sent more than 1024 bytes".
const maxBytes = 1024
body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
resp.Body.Close()
```

- **Non-2xx is not a Go `error`:** `client.Do` only returns `err != nil` for transport/network/redirect errors. A `404` or `500` comes back with `err == nil` and a body you still need to close.
- **Why `maxBytes + 1`:** `io.LimitReader(resp.Body, maxBytes)` caps RAM so an untrusted server cannot OOM your process; adding `+1` lets `len(body) > maxBytes` prove the response was truncated rather than fitting cleanly.
- **Connection reuse tradeoff:** closing `resp.Body` after stopping early (`len(body) > maxBytes`) skips `io.EOF`, so `Transport` closes the socket instead of wasting bandwidth draining the rest of an oversized response.

## Redirect bounds (`/redirect`)

By default, `http.Client` silently follows up to **10 redirects**, turns `POST` into `GET` on `301`/`302`/`303` (keeps `POST` on `307`/`308`), and strips `Authorization` headers across hosts.

```go
CheckRedirect: func(req *http.Request, via []*http.Request) error {
	return http.ErrUseLastResponse
}
```

- Returning `http.ErrUseLastResponse` stops at the first `3xx` and returns that response directly (`err == nil`, `status=302`, `Location: /target`).
- Returning any other non-nil error fails `client.Do` with that error (useful for capping hop counts via `len(via)` or blocking redirects to internal IPs for SSRF defense).

## Bug caught while building

Passing `resp.Request.Body` instead of `resp.Body` to `bufio.NewScanner(...)` panics with a nil pointer dereference on `Scan()`: a `GET` request has no request body (`resp.Request.Body == nil`).

## Not here yet

- Streaming request bodies (`io.Pipe` + `multipart.Writer`), `req.GetBody` replayability, and custom `http.RoundTripper` middleware (`httpstream`).
