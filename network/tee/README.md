# tee

An echo server whose traffic is tapped in both directions. `io.TeeReader` copies everything it reads to a logger, and `io.MultiWriter` copies everything it writes. The echo itself is one line: `io.Copy(w, r)`.

## Run

```sh
go run ./network/tee         # terminal 1
nc 127.0.0.1 9001            # terminal 2: type lines
```

Two lines typed:

```
127.0.0.1:52308 [in]: got 6 bytes, "hello\n"
127.0.0.1:52308 [out]: got 6 bytes, "hello\n"
127.0.0.1:52308 [in]: got 6 bytes, "world\n"
127.0.0.1:52308 [out]: got 6 bytes, "world\n"
127.0.0.1:52308: echoed 12 bytes, err=<nil>
```

## Tee and tap

Both words come from plumbing, and both mean "split off a copy of a flow without stopping it".

**A tee** is a T-shaped pipe fitting: one flow in, two out. Unix named its `tee` command after it. `go test ./... | tee test.log` shows the output *and* saves it.

```
input ──┬──→ continues on (stdout)
        └──→ a copy (test.log)
```

**A tap** comes from wiretapping a line. A network tap is a device on a cable that copies all the traffic to a monitoring machine while the original traffic passes through untouched.

So a tee is the mechanism (one flow becomes two), and a tap is the purpose (watching traffic without disturbing it). This wheel uses tees to build a tap.

## The code

```go
func handle(conn net.Conn) {
	defer conn.Close()
	addr := conn.RemoteAddr()

	in := tap{addr, "in"}
	out := tap{addr, "out"}

	r := io.TeeReader(conn, in)    // read from conn; each chunk is also written to in
	w := io.MultiWriter(conn, out) // write to conn; then the same chunk to out
	n, err := io.Copy(w, r)        // echo: everything read is written back
	log.Printf("%s: echoed %d bytes, err=%v", addr, n, err)
}

// tap is an io.Writer that logs what it's given
type tap struct {
	addr net.Addr
	tag  string
}

func (t tap) Write(p []byte) (int, error) {
	log.Printf("%s [%s]: got %d bytes, %q", t.addr, t.tag, len(p), p)
	return len(p), nil // nil error: a tap must not break the traffic
}
```

**`io.Copy(conn, conn)` is a complete echo server.** It reads from the connection and writes the same bytes back until EOF. Here each side is wrapped first.

**Naming `r` and `w` keeps it readable.** `io.Copy(io.MultiWriter(conn, out), io.TeeReader(conn, in))` does the same thing in one line, but you have to read it inside-out.

## TeeReader and MultiWriter

```go
r := io.TeeReader(src, w)
// r.Read(p): reads from src, then writes those same n bytes to w, then returns
//   no buffering: w sees each chunk the moment it's read
//   if writing to w fails, the error comes back as a READ error

w := io.MultiWriter(a, b)
// w.Write(p): writes p to a, then to b, in order
//   stops at the first writer that fails and returns that error
```

**Where each tap sits shows in the log order.** Each `[in]` comes before its `[out]`:

```
conn ──→ TeeReader ──→ io.Copy ──→ MultiWriter ──→ conn
             │                          │
             └──→ tap [in]              └──→ tap [out]
          (as soon as it's read)    (after it's written back)
```

**A tap must not fail.** With `TeeReader`, a failing tap turns into a read error, and `io.Copy` stops and the connection is dropped. With `MultiWriter`, a failing tap ends the copy too. `tap.Write` always returns `len(p), nil`, so watching never disturbs the traffic.

## Interfaces do the work

**Any type with a `Write` method is an `io.Writer`.** `tap` is a plain struct with one method, and that's enough for `TeeReader` and `MultiWriter` to accept it.

**Nothing knows it's tapped.** `TeeReader` returns an `io.Reader`, and `MultiWriter` returns an `io.Writer`, so `io.Copy` just sees a reader and a writer. The same wrapping works around anything: a file, a `gzip` stream, an HTTP body.

**This is the standard version of a hand-rolled wrapper.** The `logReader` in [scanwords](../scanwords) wrapped a reader by hand to log each `Read`. `io.TeeReader` is that pattern, ready-made.

**`log.Printf` is safe from many goroutines.** Every connection has its own taps, but they all log through the same logger, and each call writes one whole line.

## The cost

Wrapping hides the `*net.TCPConn`. `io.Copy` normally checks whether its source or destination has a fast path (`WriteTo` or `ReadFrom`). `*net.TCPConn` has `ReadFrom`, and on Linux that lets the kernel move bytes without copying them through the program (`splice`). A `TeeReader` or `MultiWriter` doesn't have it, so `io.Copy` falls back to its plain loop through a buffer in your memory. That's fine for debugging, and it's why production proxies don't tap by default.

## Other uses

The same two functions show up wherever a stream needs a second destination:

```go
// checksum a download while saving it: one pass over the data
h := sha256.New()
io.Copy(file, io.TeeReader(resp.Body, h))

// write to a file and the terminal at once
io.Copy(io.MultiWriter(file, os.Stdout), src)

// tap a proxy: put the tee inside the proxy's pipe to watch traffic between
// any client and server, both directions (like socat -v)
io.Copy(dst, io.TeeReader(src, tap{src.RemoteAddr(), "->"}))
```

For binary protocols such as [tlv](../tlv), log `hex.Dump(p)` instead of `%q` to get `hexdump -C`-style output.
