# unixpacket

A Unix domain sequenced-packet echo server and client (`"unixpacket"` / `SOCK_SEQPACKET`). It combines the connection lifecycle of [unixecho](../unixecho) (`Listen`, `Accept`, `Dial`, and `io.EOF` on close) with the message boundaries of [unixgram](../unixgram) (separate writes stay separate reads, and bytes past the read buffer are discarded).

Because macOS does not implement `SOCK_SEQPACKET` for `AF_UNIX`, this wheel runs on Linux (tested in a Multipass Ubuntu 24.04 VM with `~/myproj/wheels` mounted live).

## Run

On Linux:

```sh
go run ./network/unixpacket/server      # terminal 1
go run ./network/unixpacket/client      # terminal 2
```

Server output:

```
2026/12/22 23:39:38 listening on /tmp/unixpacket/server.sock
2026/12/22 23:39:38 received: "ping"
2026/12/22 23:39:38 received: "ping"
2026/12/22 23:39:38 received: "hello world"
2026/12/22 23:39:38 received: "done"
2026/12/22 23:39:38 client closed
```

Client output:

```
2026/12/22 23:39:38 reply 1: "ping"
2026/12/22 23:39:38 reply 2: "ping"
2026/12/22 23:39:38 reply 3: "hello world"
2026/12/22 23:39:38 reply 4: "done"
```

On macOS, `net.Listen("unixpacket", ...)` fails immediately with `EPROTONOSUPPORT`:

```
2026/12/22 23:39:37 listen unixpacket /tmp/unixpacket/server.sock: socket: protocol not supported
exit status 1
```

## Connections + message boundaries

The client writes all four messages before calling `Read` once, without binding a client socket file:

```go
conn, err := net.Dial("unixpacket", serverSock)
...
msgs := []string{"ping", "ping", "hello world", "done"}
for _, m := range msgs {
	if _, err := conn.Write([]byte(m)); err != nil {
		log.Fatal(err)
	}
}
```

Three behaviors distinguish `"unixpacket"` from the other two Unix socket types:

- **No client return path needed.** Unlike [unixgram](../unixgram), `net.Dial("unixpacket", ...)` pairs the client with an accepted `net.Conn` on the server, so replies work without creating a client `.sock` file.
- **Clean disconnect detection.** When the client calls `conn.Close()`, the server's `c.Read(buf)` returns `io.EOF` (`client closed`), just like `"unix"` and TCP. `"unixgram"` has no connections and no `EOF`.
- **Framing stays intact.** Four back-to-back writes arrive as four separate `Read` calls on both server and client—never merged into `"pingpinghello worlddone"` as a `"unix"` stream can do.

## Silent truncation when the buffer is too small

The trade-off for free message framing is that your read buffer must be at least as large as the largest packet you expect. Shrink the client's buffer from `make([]byte, 1024)` to `make([]byte, 4)` while keeping the server at `1024`:

```
server:
  2026/12/22 23:39:38 received: "ping"
  2026/12/22 23:39:38 received: "ping"
  2026/12/22 23:39:38 received: "hello world"
  2026/12/22 23:39:38 received: "done"
  2026/12/22 23:39:38 client closed

client (4-byte buffer):
  2026/12/22 23:39:38 reply 1: "ping"
  2026/12/22 23:39:38 reply 2: "ping"
  2026/12/22 23:39:38 reply 3: "hell"     ← "o world" silently dropped, no error
  2026/12/22 23:39:38 reply 4: "done"     ← next packet starts fresh, not "o wo"
```

With a `"unix"` stream, leftover bytes wait in the kernel buffer so reply 4 would have been `"o wo"`. With `"unixpacket"`, each `Read` consumes one whole packet and discards anything past `len(buf)` with `err == nil`—the same truncation rule shown for UDP in [udpecho](../udpecho).

`net.Conn.Read` hides the kernel's truncation flag. To detect a truncated packet, type-assert to `*net.UnixConn`, call `ReadMsgUnix(buf, nil)`, and check `flags & syscall.MSG_TRUNC != 0`.

## When it is used in practice

`"unixpacket"` stays niche in cross-platform software because macOS and Windows do not support it, and because every packet still has a maximum size. Most tools (PostgreSQL, Docker, `ssh-agent`, Go services) use `"unix"` streams with HTTP, gRPC, or explicit framing so the same protocol works over TCP too. Where `"unixpacket"` shines is Linux-only system plumbing—such as Android's `init`/`logd` and QEMU/vhost-user helpers—that wants discrete control messages plus `EOF` on client exit without writing a framing parser.

## Not here yet

- **Linux abstract sockets** (`@name` / leading `\x00`), which live in the kernel's network namespace with no filesystem entry and vanish automatically on exit.
- **Peer credentials** (`SO_PEERCRED` on Linux, `LOCAL_PEERCRED` / `LOCAL_PEERPID` on macOS) to authenticate callers by kernel-verified UID, GID, and PID.
