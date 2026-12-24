# httppool

An HTTP/1.1 client instrumented with `net/http/httptrace` to see how `http.Transport` pools and reuses TCP sockets—and the two classic ways Go code accidentally breaks reuse.

## Run

```sh
go run ./network/httppool
```

Verified output (round 2 reuses all 5 ephemeral client ports opened in round 1):

```text
--- round 1 ---
req 3: reused=false local=127.0.0.1:53382
req 1: reused=false local=127.0.0.1:53383
req 4: reused=false local=127.0.0.1:53385
req 2: reused=false local=127.0.0.1:53381
req 0: reused=false local=127.0.0.1:53384
--- round 2 ---
req 2: reused=true  local=127.0.0.1:53382
req 3: reused=true  local=127.0.0.1:53381
req 1: reused=true  local=127.0.0.1:53383
req 4: reused=true  local=127.0.0.1:53385
req 0: reused=true  local=127.0.0.1:53384
```

## Mental model

`http.Client` is a thin policy layer (timeouts, redirects, cookies). **`http.Transport` owns the TCP socket pool.**

- While a request is in flight, its TCP socket is **active**.
- When a request finishes, `Transport` tries to park the socket on a per-host **idle shelf** so the next request to that host skips the TCP (and TLS) handshake.
- Reuse only works if both conditions hold: the socket's wire stream is clean (`resp.Body` read to `io.EOF`), and the per-host idle shelf has room for it.

## Trap 1: Closing `resp.Body` without draining it

In HTTP/1.1, multiple request/response pairs share one raw TCP byte stream. If you call `resp.Body.Close()` without reading the body to `io.EOF`, unread bytes from response 1 are still sitting on the wire. Go's `Transport` sees `EOF` was never reached and tears down the socket instead of returning it to the pool—even for a 6-byte `"hello\n"` body.

```go
// Broken: every sequential request dials a brand-new TCP socket (reused=false).
resp.Body.Close()

// Fixed: read to EOF so Transport knows the wire is clean and parks the socket.
io.Copy(io.Discard, resp.Body)
resp.Body.Close()
```

- **Even on non-2xx responses** (`404`, `500`), if you don't drain and close `resp.Body`, you lose the socket.
- **Bounded drain in production:** Against untrusted or large responses, wrap the drain in `io.LimitReader(resp.Body, 4<<10)`. Small bodies hit `io.EOF` and reuse the socket; huge bodies stop after 4 KiB and drop the socket instead of wasting bandwidth reading megabytes just to keep it alive.
- **`HEAD` and empty responses** (`Content-Length: 0`) have `http.NoBody`, so there is nothing to drain.

## Trap 2: `MaxIdleConnsPerHost` defaults to `2`

With a default `&http.Client{}`, sequential requests reuse 1 socket fine—but concurrency exposes the pool limit. Running 2 rounds of 5 overlapping requests against `&http.Client{}` produces:

```text
--- round 1 ---
req 2: reused=false local=127.0.0.1:53054
req 0: reused=false local=127.0.0.1:53056
req 3: reused=false local=127.0.0.1:53053
req 1: reused=false local=127.0.0.1:53057
req 4: reused=false local=127.0.0.1:53055
req 4: dropped from pool: http: putIdleConn: too many idle connections for host
req 0: dropped from pool: http: putIdleConn: too many idle connections for host
req 1: dropped from pool: http: putIdleConn: too many idle connections for host
--- round 2 ---
req 1: reused=true  local=127.0.0.1:53053
req 4: reused=true  local=127.0.0.1:53054
req 0: reused=false local=127.0.0.1:53058
req 3: reused=false local=127.0.0.1:53063
req 2: reused=false local=127.0.0.1:53060
req 2: dropped from pool: http: putIdleConn: too many idle connections for host
req 1: dropped from pool: http: putIdleConn: too many idle connections for host
req 4: dropped from pool: http: putIdleConn: too many idle connections for host
```

Step by step:

1. **Round 1 opens 5 active sockets (`53053`–`53057`)** because Go has no default cap on active sockets (`MaxConnsPerHost: 0`).
2. **Only 2 fit on the idle shelf.** `http.DefaultMaxIdleConnsPerHost` is `2`. The first 2 sockets to finish (`53053`, `53054`) take those 2 slots; the other 3 fail `PutIdleConn` with `http: putIdleConn: too many idle connections for host` and get closed.
3. **Round 2 reuses 2 and dials 3 fresh sockets (`53058`, `53060`, `53063`)**, then drops 3 again when done. Under steady traffic against one upstream, that causes constant TCP/TLS handshakes and `TIME_WAIT` churn.

### The fix: clone `DefaultTransport` and widen the shelf

```go
tr := http.DefaultTransport.(*http.Transport).Clone()
tr.MaxIdleConnsPerHost = 10 // widen the per-host idle shelf from 2 to 10
client := &http.Client{Transport: tr}
```

Always **clone `http.DefaultTransport`** instead of writing `&http.Transport{}`. A zero-value `Transport` silently drops `DefaultTransport`'s built-in settings: dial timeouts (`30s` + TCP keepalive), `IdleConnTimeout` (`90s`), `TLSHandshakeTimeout` (`10s`), `ProxyFromEnvironment`, and HTTP/2 (`ForceAttemptHTTP2`).

## Pool knobs and turning reuse off

- **`MaxIdleConnsPerHost`** (default `2`): idle sockets kept per host. Set this to match your peak concurrency against an upstream.
- **`MaxIdleConns`** (default `100`): total idle sockets across *all* hosts combined.
- **`MaxConnsPerHost`** (default `0`, unlimited): hard cap on **active + idle** sockets per host. Set this when you want to avoid overwhelming a downstream server.
- **`req.Close = true`:** disables keep-alive for a single request (sends `Connection: close`).
- **`tr.DisableKeepAlives = true`:** disables pooling for the entire client (useful when hitting a load balancer that only re-balances on new TCP connections).
- **Reuse the `http.Client`:** `http.Client` and `http.Transport` are safe for concurrent use. Creating a new `Transport` per request defeats pooling and leaks idle sockets until `IdleConnTimeout`.

## Notes

- **Why `httptest.NewServer`:** It is not a mock—it runs a real `http.Server` on a real loopback TCP socket (`127.0.0.1:0`), picks a free ephemeral port with no startup race, and shuts down cleanly via `defer srv.Close()`.
- **Why `time.Sleep(10 * time.Millisecond)` between rounds:** After `resp.Body.Close()` returns in your goroutine, `Transport`'s background `readLoop` goroutine runs `tryPutIdleConn` asynchronously. The brief pause lets all 5 sockets finish landing on the idle shelf before round 2 starts.
- **HTTP/2:** Over HTTPS, Go negotiates HTTP/2 automatically (ALPN) and multiplexes many concurrent streams onto a single TCP socket, so per-host socket pooling matters much less than in HTTP/1.1.
- **Not here yet:** timeouts, cancellation, response size caps, and redirects (`httpbounds`), plus streaming request bodies and custom `http.RoundTripper` middleware (`httpstream`).
