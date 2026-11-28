# proxy

A TCP proxy. It accepts a client, dials an upstream server, and copies bytes both ways with `io.Copy` until both sides are done. The interesting part is the end: the proxy has to pass on the *end* of the stream, not just the bytes.

## Run

```sh
go run ./network/tcpecho/server      # terminal 1: the upstream, on 9000
go run ./network/proxy               # terminal 2: the proxy, on 9001
nc 127.0.0.1 9001                    # terminal 3: type lines, they come back through the proxy
```

A real run: two lines typed, then Ctrl-C. All three logs merged:

```
10:39:59  nc connects to the proxy            conn A: nc 51792 ⇄ proxy 9001
          proxy dials tcpecho                 conn B: proxy 51793 ⇄ tcpecho 9000
          tcpecho: accepted connection from 127.0.0.1:51793

10:40:02  "hoooo"  nc → A → proxy → B → tcpecho      tcpecho: read 6 bytes
                   tcpecho → B → proxy → A → nc      tcpecho: wrote 6 bytes; nc prints it
10:40:08  same again                                  read 6 / wrote 6

10:40:09  Ctrl-C: nc dies, its kernel sends FIN on A
          proxy:   127.0.0.1:51792 -> 127.0.0.1:9000: copied 12 bytes, err=<nil>
                   CloseWrite(B): FIN to tcpecho
          tcpecho: read from 127.0.0.1:51793: EOF
                   closing connection             its handler returns: FIN on B
          proxy:   127.0.0.1:9000 -> 127.0.0.1:51792: copied 12 bytes, err=<nil>
                   127.0.0.1:51792 done
```

**There are two connections and two client ports.** `51792` is nc's side of conn A. `51793` is the proxy's own side of conn B. tcpecho never sees nc: its client is the proxy.

**The byte counts appear only at the end.** `io.Copy` reports its total when it returns, so the proxy logs once per direction. The per-message traffic shows only in tcpecho's log.

**Ctrl-C still gives `err=<nil>`.** When a process dies, its kernel closes its sockets with a FIN, so the proxy sees a normal EOF, not a reset.

You can also use nc at both ends and type on either side:

```sh
nc -l 127.0.0.1 9000                 # the upstream; accepts one connection, then exits
go run ./network/proxy
nc 127.0.0.1 9001                    # the client
```

## The code

```go
func proxy(client net.Conn) {
	defer client.Close()
	upstream, err := net.Dial("tcp", upstreamAddr)
	if err != nil {
		log.Print(err) // upstream down: drop this client
		return
	}
	defer upstream.Close()

	// each direction blocks in its own read loop, so each gets a goroutine
	var wg sync.WaitGroup
	wg.Go(func() { pipe(upstream, client) }) // client → upstream
	wg.Go(func() { pipe(client, upstream) }) // upstream → client
	wg.Wait() // close only after BOTH directions are done
}

func pipe(dst, src net.Conn) {
	n, err := io.Copy(dst, src) // returns when src sends FIN (err == nil) or fails
	log.Printf("%s -> %s: copied %d bytes, err=%v", src.RemoteAddr(), dst.RemoteAddr(), n, err)
	dst.(*net.TCPConn).CloseWrite() // forward the FIN; dst stays open for reading
}
```

**Two directions need two goroutines.** Each `io.Copy` sits in a blocking `Read` on its own source. One goroutine can't wait on both.

**Wait for both before closing.** The deferred `Close` calls run only after `wg.Wait()`. Closing as soon as one direction ends would cut off the other.

## io.Copy

`io.Copy` is the read loop from [readloop](../readloop), done for you: `Read` into a buffer, `Write` it out, repeat.

```go
n, err := io.Copy(dst, src) // n: total bytes written to dst (int64)

// src ends cleanly (peer sent FIN)  → n, nil     EOF is how a copy is supposed to end
// reading src fails (reset, timeout) → n, err     e.g. "connection reset by peer"
// writing dst fails (dst gone)       → n, err     e.g. "broken pipe"
// dst writes fewer bytes than given  → n, io.ErrShortWrite
```

It never returns `io.EOF`. `n` counts everything copied before the stop, even when `err != nil`.

**It takes a shortcut when it can.** If `src` has a `WriteTo` method or `dst` has a `ReadFrom` method, `io.Copy` hands the job over instead of running its own loop. `*net.TCPConn` has `ReadFrom`, and on Linux that lets the kernel move bytes straight between the two sockets (`splice`) without copying them through the program.

## Forwarding the FIN

A FIN only travels on its own connection. The client's FIN ends at the proxy, so the upstream can't see it unless the proxy sends one of its own:

```
client ══ conn A ══ proxy ══ conn B ══ upstream

client   ──FIN──→ proxy      copy A→B returns (EOF)
proxy    ──FIN──→ upstream   CloseWrite(B): "the client is done"
upstream          reads EOF, sends any last replies, closes
upstream ──FIN──→ proxy      copy B→A returns (EOF)
proxy    ──FIN──→ client     CloseWrite(A): client reads EOF, exits
```

**Remove the `CloseWrite` line and it hangs.** With `printf 'hello\nworld\n' | nc 127.0.0.1 9001`, nc still gets the echo, but then nothing ever ends:

```
the client's FIN stops at the proxy
→ tcpecho never sees EOF, so it blocks in Read waiting for more
→ the upstream → client copy blocks waiting for tcpecho
→ nc waits for the proxy, forever
```

A blocked `Read` wakes up only for data, a FIN (EOF), or an error such as a reset or a deadline. `CloseWrite` provides the FIN.

**Why not `Close()`?** It would end the upstream's read too, but it also stops receiving. Replies still on their way back would be dropped and answered with an RST. `CloseWrite` closes only the sending direction, so replies still come back.

## What receiving a FIN does

A FIN closes **one direction**: the peer is done sending. Your side is unaffected:

```go
conn.Read(buf) // "hello"    data that arrived before the FIN is still read normally
conn.Read(buf) // 0, io.EOF  the FIN shows up as EOF, after all earlier data
conn.Read(buf) // 0, io.EOF  and every Read after that, immediately
conn.Write(b)  // still works: your sending direction is untouched
```

EOF isn't a "disconnect" event. It's the FIN reaching the front of the queue.

**Receiving a FIN doesn't close anything by itself; the program decides.** tcpecho's handler returns on EOF, and its deferred `Close` sends its FIN. `nc -l` also closes its side as soon as it reads EOF. Here the proxy logs both directions ending in the same second:

```
10:45:01  51847 -> 9000: copied 3 bytes, err=<nil>   ← client gone: FIN forwarded to nc -l
10:45:01  9000 -> 51847: copied 0 bytes, err=<nil>   ← nc -l answered with its own FIN at once
10:45:01  51847 done
```

A program can also decide to keep sending. For example, a server can read a whole request until EOF and only then send its reply. Half close is what makes that possible, and the proxy's `CloseWrite` keeps that option open for whatever the upstream is.

**Not closing after EOF leaks sockets.** A connection that has received a FIN sits in `CLOSE_WAIT` until the program calls `Close`. A program that reads EOF but never closes leaves one stuck socket (one file descriptor) per connection:

```sh
netstat -an | grep CLOSE_WAIT   # a growing pile means something isn't closing
```

The `defer ... Close()` in every handler is what prevents it.

## The type assertion

```go
dst.(*net.TCPConn).CloseWrite()
```

Every conn here comes from TCP `Accept` or `Dial`, so this can't fail. But an assertion without `ok` **panics** if the value isn't that type, for example a `*tls.Conn`, a `*net.UnixConn`, or `net.Pipe()` in a test. The safer forms are:

```go
// comma-ok on the concrete type: only TCP half-closes
if tc, ok := dst.(*net.TCPConn); ok {
	tc.CloseWrite()
} else {
	dst.Close()
}

// ask for the behavior: TCP, TLS and Unix conns all half-close
if cw, ok := dst.(interface{ CloseWrite() error }); ok {
	cw.CloseWrite()
} else {
	dst.Close()
}
```

**Keep the `else`.** A conn that can't half-close and gets *nothing* never sends its peer an end, which is the same hang as removing `CloseWrite`.

Asking for a behavior with an interface check is how Go handles optional capabilities. `io.Copy` checks `src.(io.WriterTo)` and `dst.(io.ReaderFrom)` the same way before falling back to its plain loop.

## Not here yet

- **Deadlines.** A client or upstream that goes silent without closing keeps both goroutines blocked forever. See [heartbeat](../heartbeat).
- **One side failing.** If the upstream never closes after receiving the FIN, the proxy waits for it. Real proxies close both connections when either direction fails or idles too long.
- **Limits.** Every client costs two connections and two goroutines, with no cap.
