# tcping

Ping over TCP. Instead of an ICMP echo, it times how long a TCP handshake takes, which is about one round trip. It works where ICMP is blocked and needs no special privileges. A refused connection still counts as an answer.

## Run

```sh
go run ./network/tcping google.com:443          # until Ctrl-C
go run ./network/tcping -c 3 127.0.0.1:9000     # stop after 3
nc -lk 127.0.0.1 9000                           # something to ping: -l listen, -k keep
                                                # listening (plain -l exits after one)
```

The three outcomes, from real runs:

```
$ tcping -c 2 127.0.0.1:9162                   something listening
connected to 127.0.0.1:9162: time=679µs
connected to 127.0.0.1:9162: time=1.385ms
min/avg/max = 679µs/1.032ms/1.385ms

$ tcping 127.0.0.1:9163                        nothing listening (then Ctrl-C)
refused by 127.0.0.1:9163: time=1.312ms, (host up, port closed)
refused by 127.0.0.1:9163: time=1.309ms, (host up, port closed)

$ tcping -c 1 192.0.2.1:80                     an address that never answers
no reply from 192.0.2.1:80: dial tcp 192.0.2.1:80: i/o timeout

$ tcping google.com:443                        over the internet
connected to 64.233.176.113:443: time=144.363ms
connected to 64.233.176.113:443: time=64.056ms
connected to 64.233.176.113:443: time=97.094ms

$ tcping nosuchhost.invalid:80
lookup nosuchhost.invalid: no such host        (exit 1)
```

## Why not ICMP

The real `ping` doesn't use TCP or UDP. **ICMP** is its own protocol, sitting directly on IP, with no ports and no connection. The IP header has a one-byte *protocol* field (byte 9 in IPv4) that says what the payload is:

```
protocol = 6   → TCP   (ports, handshake, stream)
protocol = 17  → UDP   (ports, datagrams)
protocol = 1   → ICMP  (no ports: a type and code say what the message is)
```

An echo request is an 8-byte header plus any data. Here's a whole ping packet to `127.0.0.1` carrying `hi`:

```
45 00 00 1e 00 00 00 00 40 01 7c dd 7f 00 00 01 7f 00 00 01 │ 08 00 7d 61 12 34 00 01 68 69
│     │                 │  │        └ source    └ dest      │ │  │  │     │     │     └ data "hi"
│     │                 │  └ protocol 1 = ICMP              │ │  │  │     │     └ sequence 1
│     │                 └ ttl 64                            │ │  │  │     └ identifier 0x1234
│     └ total length 30                                     │ │  │  └ checksum
└ IPv4, 20-byte header                                      │ │  └ code 0
                                         IP header ─────────┘ └ type 8 = echo request

reply: 00 00 85 61 12 34 00 01 68 69   type 0 = echo reply; same id, sequence and data
```

- **Identifier:** which ping process sent it. With no ports, this is how replies find the right program.
- **Sequence:** increases with every request (`icmp_seq=1, 2, 3…`), so lost or reordered replies show up.
- **Data:** ping puts a send timestamp here. The reply echoes it back, so the round-trip time is "now minus the timestamp".
- **The reply comes from the other machine's kernel.** No program there is involved, and no port needs to be open.

ICMP carries other messages too: "destination unreachable" (type 3), and "time exceeded" (type 11). Each router decrements the TTL, and the one that hits 0 sends a "time exceeded" back. That's how `traceroute` finds each hop. In IPv6, the field is called *Next Header*, and ICMPv6 is protocol 58.

**Why a TCP ping:** sending ICMP needs a raw socket (root) or a special socket type, and many networks drop ICMP entirely. A TCP connect needs neither, and it goes wherever real traffic goes.

## A handshake is one round trip

The handshake has three packets, but `Dial` waits for only two of them:

```
Dial (your program)       your kernel                       server
connect() ─────────────→  SYN ──────────────────────────→                      ┐ timer
park, wait                                                ← SYN-ACK             ┘ 1 round trip
                          match it, send ACK ───────────→  (fire and forget)
wake up ←──────────────   mark connected
Dial returns
```

**How Dial knows the SYN-ACK arrived** (Go's `net/fd_unix.go`):

```
connect(fd)               non-blocking: returns EINPROGRESS at once; the kernel sends SYN
fd.pfd.WaitWrite()        park the goroutine until the socket is writable
                          (registered with kqueue on macOS, epoll on Linux)
SYN-ACK arrives           the kernel matches it to the socket: same 4-tuple
                          (both ip:ports), and it acknowledges our sequence number + 1
                          → sends the ACK → marks the socket connected → kqueue fires
goroutine wakes
getsockopt(SO_ERROR)      0 → connected; ECONNREFUSED → an RST came back instead
```

Your program never sends or receives any of the three packets itself. The kernel does all of it, the same way it finishes handshakes before `Accept` returns on a server. That's also how portscan could have thousands of dials in flight: each goroutine parked on its own socket until kqueue woke it.

**It measures the server's kernel, not its program.** The kernel answers the SYN before any `Accept`. A server whose program is completely hung still "pings" fine, the same blind spot [heartbeat](../heartbeat) deals with.

**A lost packet shows up as a jump of about 1s.** If the SYN or SYN-ACK is dropped, the kernel resends the SYN after a timeout (usually 1s at first). That ping reads around 1s plus the round trip. It's packet loss looking like latency.

## Three outcomes

```go
switch {
case err == nil:
	// SYN-ACK came back: connected, time ≈ one round trip
case errors.Is(err, syscall.ECONNREFUSED):
	// an RST came back: the host is up, nothing listens on that port,
	// and the time is still a real round trip
default:
	// no reply at all (timeout, no route): down and filtered look the same
}
```

**A refusal is still an answer.** The RST proves the host is up. Only "no reply" leaves you guessing between down, filtered by a firewall, or dropped on the way.

## Resolve once, before pinging

```go
addr, err := net.ResolveTCPAddr("tcp", flag.Arg(0)) // one lookup, picks one address
...
dialer.DialContext(ctx, "tcp", addr.String())       // every ping: same IP, no DNS
```

Dialing the *name* every time puts two things inside the measurement. Three lookups of `google.com`:

```
14.295ms  [… 10 addresses: 4 IPv6, 6 IPv4 …]   ← first lookup: a real DNS query
   902µs  [… the same 10, in a different order …] ← answered from a cache
   710µs  [… same order as the 2nd …]
```

- **The DNS time lands in your latency:** about 14ms the first time, about 1ms from cache, and back up when the cache expires.
- **The address changes:** ten addresses in a changing order means pings can hit different servers, or IPv6 one time and IPv4 the next.

Resolving once pins one server. That's why the output says `connected to 64.233.176.113:443`, not the name. The real `ping` does the same: `PING google.com (142.250.x.x)`.

**For an IP it costs nothing:** `ResolveTCPAddr` just parses `127.0.0.1:9000`. `localhost` is looked up in `/etc/hosts` without a network query. Either way, a bad port or unknown host fails right there, before any pinging starts.

**Exit when it fails.** Without `os.Exit(1)` after the error, the program carried on with `addr == nil` and pinged forever:

```
lookup nosuchhost.invalid: no such host
no reply from <nil>: dial tcp: address <nil>: missing port in address
no reply from <nil>: dial tcp: address <nil>: missing port in address
...
```

## The wait between pings

```go
select {
case <-ctx.Done():           // Ctrl-C: stop waiting immediately
case <-time.After(interval): // or 1s passed: time for the next ping
}
```

**Why not `time.Sleep(interval)`?** Sleep can't be interrupted, so Ctrl-C right after a ping would sit there for up to a second. The `select` wakes on whichever happens first.

**Why do both cases have no code?** The `select` only blocks. The ctx check after `ping` decides what happens next.

The wait runs before every ping, so the first one goes out after 1s. Wrapping it in `if sent > 0 { … }` sends the first ping immediately.

## ctx.Err() vs err

Two sources answer two different questions:

```go
d, err := ping(ctx, addr)

err        // what happened to THIS attempt   (the target's answer, or why there wasn't one)
ctx.Err()  // did WE decide to stop, and why  (nil = keep going; Canceled = Ctrl-C)
```

```go
if ctx.Err() != nil && err != nil {
	break
}

// err == nil, ctx.Err() == nil  → success                        → count it
// err != nil, ctx.Err() == nil  → the target's answer (refused, timeout) → count it
// err != nil, ctx.Err() != nil  → we stopped it                  → break, don't count
// err == nil, ctx.Err() != nil  → succeeded just before Ctrl-C   → count it; the next
//                                  wait ends at once, the next ping fails, and this breaks
```

**Rule 1: when we stop, an error is our doing, not the target's.** Canceling ctx makes any ctx-aware call fail on purpose. Checking `err` alone, Ctrl-C mid-dial would print `no reply from 192.0.2.1:80: … operation was canceled` and count a loss that never happened.

**Rule 2: a success is a success, whenever it arrived.** That's why `err != nil` is part of the condition. Without it, a ping that connected a microsecond before Ctrl-C would be thrown away.

**Rule 3: none of this works unless the call takes the ctx.** That's the next section.

What Ctrl-C mid-dial returns: the per-ping timeout context is a child of the Ctrl-C context, so it carries the parent's reason (the context tree from [portscan](../portscan)):

```
Ctrl-C during a dial   → "dial tcp …: operation was canceled"   errors.Is(err, context.Canceled)
Ctrl-C during the wait → the next dial fails at once with the same error
2s with no answer      → "dial tcp …: i/o timeout"              context.DeadlineExceeded
```

`main` doesn't inspect which one it got. It asks the parent, `ctx.Err()`, why things stopped.

## The runaway loop

An early version had `Dial` instead of `DialContext` in `ping`:

```go
conn, err := dialer.Dial("tcp", addr.String())             // ctx created, never used
conn, err := dialer.DialContext(ctx, "tcp", addr.String()) // the fix
```

Ctrl-C didn't stop it. Instead it pinged as fast as it could, 604 pings in half a second:

```
Ctrl-C → ctx canceled
select → ctx.Done() is ready: returns immediately, no more 1s wait
ping   → Dial doesn't know about ctx: connects fine, err == nil
ctx.Err() != nil && err != nil → false: no break
→ select returns at once → ping → ping → ping …
```

The `&& err != nil` check relies on the operation *failing* once ctx is canceled. A call that ignores ctx never fails, so the check never fires. The same bug also dropped the 2s timeout: a dial to an address that doesn't answer waited for the OS default, about 75s.

**Stopping a program that catches Ctrl-C:**

```
Ctrl-\               SIGQUIT isn't caught: Go exits and prints every goroutine's stack
kill <pid>           SIGTERM isn't caught either
pgrep -fl go-build   find the pid of anything started with go run
```

That loop also hammered `google.com:443` for a few seconds. Against a small server, or one with rate limiting, a tight connect loop gets your IP throttled or blocked, which is why the interval (and [reconnect](../reconnect)'s backoff) exists.

## Go details

**Don't name a variable after a package.** `for _, time := range times` shadows the `time` package inside the loop, and any `time.` call there stops compiling. Use `d`.

**Raw bytes can scramble the terminal.** Printing binary straight to a terminal can contain an escape sequence (`ESC ( …`) that switches its character set. After that, `[ ] @ ^` show up as `é ê à î` until you run `reset` or `printf '\033(B'`. The program's output is fine; only the drawing changed. Pipe binary through `xxd` or `hexdump -C` instead.
