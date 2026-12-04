# udpecho

A UDP echo server and client, the first UDP wheel. The server is one socket for everyone: no handshake, no `Accept`, no connections. Each datagram arrives on its own with its sender's address. The client "dials", which on UDP means pinning one peer, not connecting.

## Run

```sh
go run ./network/udpecho/server     # terminal 1
go run ./network/udpecho/client     # terminal 2: type lines, they come back
nc -u 127.0.0.1 9001                # also works as a client (type lines)
```

```
client: 127.0.0.1:61730 → 127.0.0.1:9001
client: received: "first"
server: received 5 bytes from 127.0.0.1:61730: "first"
server: wrote 5 bytes to 127.0.0.1:61730
```

## The server

```go
pc, err := net.ListenPacket("udp", "127.0.0.1:9001") // one socket receives from everyone
...
buffer := make([]byte, 1024)
for {
	n, addr, err := pc.ReadFrom(buffer)  // exactly one datagram, plus who sent it
	...
	n, err = pc.WriteTo(buffer[:n], addr) // no connection to reply on: say where it goes
	...
}
```

**`ListenPacket`, not `Listen`.** It returns a `net.PacketConn`, named `pc` after the type's initials (as `ln` is for a `Listener`). There's no `Accept` and no per-client connection. Datagrams from every sender land in this one socket.

**`ReadFrom` returns the sender with each datagram.** The socket is shared, so every read says who it came from. Two nc clients show two different ports:

```
received 8 bytes from 127.0.0.1:51904: "from nc\n"
received 2 bytes from 127.0.0.1:50269: "hi"
```

**No `go handle`.** With TCP, each client has its own connection blocked in its own `Read`, so each needs a goroutine. With UDP there's one socket and one stream of independent datagrams, so a single loop reads them all, whoever sent them:

```
TCP: Accept → conn A → goroutine (Read, Read, …)
              conn B → goroutine (Read, Read, …)
UDP: one socket → ReadFrom (A) → ReadFrom (B) → ReadFrom (A) → …   one loop
```

You'd add a goroutine per datagram only when handling one is slow. Then copy the data first, because the next `ReadFrom` reuses the buffer:

```go
go handle(pc, buffer[:n], addr) // BUG: the next ReadFrom overwrites buffer while handle reads it
msg := bytes.Clone(buffer[:n])  // give each goroutine its own copy
go handle(pc, msg, addr)        // WriteTo on a PacketConn is safe from many goroutines
```

## Datagrams, not a stream

**Boundaries are kept.** One send is one datagram, which is one read. Two sends of 3 bytes arrive as two reads. With TCP they could have merged, as in [scanwords](../scanwords):

```sh
(printf 'one'; sleep 0.1; printf 'two') | nc -u -w1 127.0.0.1 9001
```

```
received 3 bytes from 127.0.0.1:59443: "one"
received 3 bytes from 127.0.0.1:59443: "two"
```

There's no framing problem to solve: a datagram *is* the message.

**A buffer that's too small cuts the datagram, silently.** One 2000-byte datagram into the 1024-byte buffer:

```sh
python3 -c "import socket; socket.socket(socket.AF_INET, socket.SOCK_DGRAM).sendto(b'x'*2000, ('127.0.0.1', 9001))"
```

```
received 1024 bytes from 127.0.0.1:63993: "xxxx…"     the other 976 bytes are gone, no error
```

With TCP, the rest would wait for the next `Read`. With UDP, each `ReadFrom` takes one whole datagram, and whatever doesn't fit is thrown away. Size the buffer for the largest datagram you expect. (This test uses Python because nc splits its input into 1024-byte datagrams itself, which looks like two datagrams instead of one cut one.)

**How big can a datagram be?** In theory 65,507 bytes over IPv4. In practice:

```
macOS default limit: net.inet.udp.maxdgram = 9216    sending 9217 bytes → "message too long"
Ethernet MTU 1500 → about 1472 bytes of payload fits one packet
```

Anything bigger than the path's MTU gets split into IP fragments, and losing any one fragment loses the whole datagram. That's why real protocols stay small: classic DNS used 512 bytes, and QUIC sends about 1200.

## A datagram sent to nobody just vanishes

The first test run sent `hello` a moment before the server had bound its port. Nothing happened at all: nc printed nothing, the server logged nothing, and nobody got an error. With TCP, that would have been "connection refused". With UDP, there's no handshake to fail, so the datagram is simply gone.

That's UDP's deal. **No delivery guarantee, no ordering, no "it arrived".** On localhost nothing gets lost or reordered, but on a real network datagrams can be dropped, duplicated or arrive out of order, and only your application can notice.

## The client

```go
conn, err := net.Dial("udp", "127.0.0.1:9001") // sends nothing; pins the peer
...
for scanner.Scan() {
	conn.Write([]byte(scanner.Text())) // one Write = one datagram
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, err := conn.Read(buffer)
	...
}
```

**`Dial` on UDP sends nothing.** There's no handshake. It only records the peer on the socket, so it succeeds even when no server exists. After that:
- `Write` sends to that peer, without needing an address each time.
- **The kernel drops datagrams from anyone else.** While the client waited, `printf 'INTRUDER' | nc -u -w1 127.0.0.1 <client port>` sent a datagram straight to it, and the client never saw it. The client's port is in its first log line (`127.0.0.1:61730 → 127.0.0.1:9001`), or use `lsof -nP -iUDP@127.0.0.1` while it runs.
- ICMP errors about that peer can be reported back (see below).

**Every UDP socket is a listener.** With TCP, a listener only accepts, and data flows on separate connected sockets. UDP has one kind of socket: bound to a local port, receiving whatever arrives there. A client's port is as open as a server's, which is why the interloper could send to it. "Listen" in `ListenPacket` just means "get a socket bound to a port".

**Two ways to write a UDP client:**

```go
// unconnected, the same kind of socket as the server
pc, _ := net.ListenPacket("udp", "127.0.0.1:0") // :0 = any free port
pc.WriteTo(msg, serverAddr)
n, from, _ := pc.ReadFrom(buf)                  // from ANYONE: check `from` yourself

// connected
conn, _ := net.Dial("udp", "127.0.0.1:9001")
conn.Write(msg)
n, _ := conn.Read(buf)                          // only the server's datagrams get through
```

Use `Dial` when you talk to one peer, which is most clients. Use `ListenPacket` when one socket talks to many peers: a server, or a client that queries several servers at once.

**The deadline isn't optional.** With TCP, a dead peer eventually gives you EOF or a reset. With UDP, a lost datagram gives you *nothing*, ever. Without `SetReadDeadline`, `Read` would wait forever.

**Check the scanner after the loop.** As in the tcpecho client, `Scan` returns false both when stdin ends (Ctrl-D) and when reading it fails, so `scanner.Err()` after the loop tells them apart. It's `nil` for a plain Ctrl-D.

## What Read returns

```go
n, err := conn.Read(buffer)
// reply arrived                          → n > 0, err == nil
// ICMP "port unreachable" came back       → "read: connection refused"
//                                           errors.Is(err, syscall.ECONNREFUSED)
// nothing in 2s                           → "i/o timeout"
//                                           errors.Is(err, os.ErrDeadlineExceeded)
```

The client just logs both errors and moves on, which is the right default. To react differently to each, branch on them:

```go
n, err := conn.Read(buffer)
switch {
case err == nil:
	log.Printf("received: %q", buffer[:n])
case errors.Is(err, syscall.ECONNREFUSED):
	log.Print("nothing listening on the server port (ICMP said so)")
case errors.Is(err, os.ErrDeadlineExceeded):
	log.Print("no reply: lost, no server, or slow; can't tell which")
default:
	log.Print(err)
}
```

The `Write` before it almost never fails, even with no server. It only hands the datagram to your kernel. The ICMP reply arrives *after* `Write` has returned, so it can only show up on a later call, here the `Read`. Only a dialed socket gets it: an unconnected one has no single peer for the kernel to blame.

The ICMP message is "destination unreachable" (type 3) with code 3, "port unreachable". The server machine's kernel sends it when a datagram arrives for a port nothing is bound to. It's the same ICMP protocol as ping's echo, covered in [tcping](../tcping).

**"Connection refused" is a hint, not a guarantee.** With the server stopped, the same dialed socket alternated:

```
read udp 127.0.0.1:56823->127.0.0.1:9001: read: connection refused
read udp 127.0.0.1:56823->127.0.0.1:9001: i/o timeout
read udp 127.0.0.1:56823->127.0.0.1:9001: read: connection refused
read udp 127.0.0.1:56823->127.0.0.1:9001: i/o timeout
```

Python on the same Mac does exactly the same, so it's the macOS kernel, not Go:

```
new socket for every send       → refused every time
same socket, one send at a time → refused, timeout, refused, …
same socket, two sends at once  → refused, timeout: two ICMPs, one error
```

The ICMP message comes back every time, but a socket holds at most one pending error, not a queue, and macOS reports it on a reused socket only every other time. Linux behaves differently. The rule is: **use the refusal as an early signal when it shows up, and make the code correct with the deadline alone.**

## nc and UDP

```
-u    use UDP instead of TCP
-w1   quit after 1 second with nothing happening
```

UDP has no close and no FIN. After `printf … | nc -u` sends, nc can't know whether more replies are coming, so it would wait forever. `-w1` ends it after a second of silence. It's the same idea as the client's deadline: with UDP, "done" can only mean "nothing arrived for a while". Leave `-w` off when typing interactively.

**Use `127.0.0.1`, not `localhost`.** With UDP, `localhost` fails silently:

```
$ printf 'via localhost\n' | nc -v -u -w1 localhost 9001
Connection to localhost port 9001 [udp/*] succeeded!     ← the server got nothing

$ printf 'via ip\n' | nc -u -w1 127.0.0.1 9001
via ip                                                   ← echoed
```

`localhost` resolves to `::1` first. With TCP, nc would get "connection refused" there and fall back to `127.0.0.1`. With UDP there's no handshake to fail, so the datagram goes to `[::1]:9001`, where nothing listens, and nc never tries again. nc's "succeeded!" means nothing for UDP.

## Not here yet

- **Reliability.** Retries, sequence numbers and acknowledgements are all up to the application. That's what TFTP, DNS retries and QUIC build on top of UDP.
- **Receive buffer overflow.** If datagrams arrive faster than the loop reads them, the kernel's buffer fills up and new ones are dropped silently. On this Mac it's about 768 KiB (`net.inet.udp.recvspace`); a burst of 5000 small datagrams on localhost all fit.
