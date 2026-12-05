# mtuprobe

Finds the biggest UDP datagram that can leave this machine toward a destination without being fragmented. It turns on "don't fragment" for a UDP socket, then binary-searches the datagram size: the kernel either sends a probe whole or refuses it with "message too long". Adding the 28 bytes of headers to the largest accepted payload gives the MTU.

The first wheel with a dependency: `golang.org/x/sys/unix`, for the socket option.

## Run

```sh
go get golang.org/x/sys                    # once; already in go.mod
go run ./network/mtuprobe 192.0.2.1:9      # the route to the internet
go run ./network/mtuprobe 127.0.0.1:9      # loopback
```

```
$ go run ./network/mtuprobe 192.0.2.1:9
probe 32754 bytes: too big
probe 16377 bytes: too big
probe  8188 bytes: too big
probe  4094 bytes: too big
probe  2047 bytes: too big
probe  1023 bytes: fits
probe  1535 bytes: too big
probe  1279 bytes: fits
probe  1407 bytes: fits
probe  1471 bytes: fits
probe  1503 bytes: too big
probe  1487 bytes: too big
probe  1479 bytes: too big
probe  1475 bytes: too big
probe  1473 bytes: too big
probe  1472 bytes: fits
largest payload size 1472 bytes, packet size 1500 bytes

$ go run ./network/mtuprobe 127.0.0.1:9
...
largest payload size 9216 bytes, packet size 9244 bytes
not the MTU: macOS send limit net.inet.udp.maxdgram 9216 bytes
```

**Why `192.0.2.1:9`.** The address only picks the **route**, and the route picks the MTU. The kernel checks each datagram against the MTU of the interface it would leave through, so any internet address gives the default route through `en0`. `192.0.2.1` is TEST-NET-1, reserved for documentation and assigned to nobody, so the probes that do leave reach no one and nothing replies. `1.1.1.1:9` (Cloudflare's resolver, the address the book's ping uses) gives the same answer. Port 9 is the traditional "discard" port: UDP needs *some* port, and this one says "no answer expected". Only the probes that fit actually leave the machine; the too-big ones are refused locally.

## MTU and fragmentation

**MTU (Maximum Transmission Unit)** is the biggest packet one network link can carry. It belongs to the link (layer 2), and everything above it inherits the limit:

```
L7  application   HTTP, DNS, your protocols
L4  transport     TCP, UDP                 ports; TCP's MSS
L3  network       IP (+ ICMP)              addresses, routing, TTL, fragmentation, DF
L2  link          Ethernet, Wi-Fi          frames, the MTU
L1  physical      cable, radio
```

Almost everything on a network today runs over IP. The exceptions are things that never leave one link (ARP, switch protocols, Wi-Fi management frames), non-internet networks (Bluetooth, USB, the CAN bus in cars), and Unix domain sockets, which never leave the machine and have no IP, ports or MTU at all.

**Typical MTUs** (this Mac: `en0 1500`, `lo0 16384`, a `utun` tunnel at 1380, `gif0` at 1280):

```
1500    Ethernet and Wi-Fi: the internet's de facto standard
1492    DSL with PPPoE (8 bytes for its header)
1420    WireGuard VPN default; ~1400 for other VPNs
1450    Docker/Kubernetes overlay networks (VXLAN adds 50 bytes)
9000    "jumbo frames", inside data centers
16384   macOS loopback; Linux loopback is 65536
1280    IPv6 minimum: no IPv6 link may be smaller
576     the old IPv4 minimum every host must accept
```

A packet crosses many links, and the smallest MTU along the way, the **path MTU**, is the one that counts. On the open internet assume 1500, and to be safe everywhere stay near 1280. That's why QUIC starts at 1200-byte packets.

**Fragmentation** is IPv4's way of sending a packet bigger than the next link allows: split it into pieces, each with its own IP header and an offset, and put them back together only at the final destination. Everyone avoids it, because:
- **Losing one piece loses the whole datagram.** Fragments are never resent one by one.
- **Firewalls and NATs often drop fragments.** Only the first piece carries the UDP ports.
- **The receiver must hold pieces in memory** until all arrive, which has been the target of attacks.

**DF ("Don't Fragment")** is one bit in the IPv4 header, in the same 2-byte field fragments use:

```
bytes 6–7 of the IPv4 header: flags (3 bits) + fragment offset (13 bits)
  bit 0  reserved
  bit 1  DF  Don't Fragment: "drop me rather than split me"
  bit 2  MF  More Fragments: "another piece follows"
  offset     where this piece belongs, in 8-byte units
00 00 = a normal packet; 40 00 = DF set
```

A router that can't forward a DF packet drops it and sends back ICMP "fragmentation needed" (type 3, code 4) with the MTU it *could* handle, and the sender shrinks its packets. That's **path MTU discovery**. IPv6 has no DF bit because its routers never fragment: they send ICMPv6 "Packet Too Big", and only the sender may fragment.

**When it goes wrong:** networks that block *all* ICMP also block "fragmentation needed". Then big DF packets vanish silently while small ones work. That's the classic **MTU black hole**: SSH logs in but hangs on a big screen of output, or a VPN loads some sites and not others.

**How each protocol copes.** The limit applies to every IP packet; what differs is who keeps packets small:

```
MTU 1500 = one IP packet ≤ 1500 bytes
  ICMP: 20 IP + 8 ICMP header + ≤1472 data   ← ping -D
  UDP:  20 IP + 8 UDP header  + ≤1472 data   ← you choose the size: this wheel
  TCP:  20 IP + 20 TCP header + ≤1460 data   ← TCP chooses for you
```

- **TCP** announces its **MSS** (Maximum Segment Size, usually 1500 − 20 − 20 = 1460) in its SYN, sizes segments to fit, and usually sets DF itself. Your code never notices. That's part of why [readloop](../readloop)'s single 16 MiB `Write` arrived as many reads.
- **UDP and ICMP** send exactly what you hand them as one IP packet. Too big means fragmented, or refused with DF. That's why real UDP protocols stay under about 1200–1472 bytes: classic DNS used 512.

## The same thing with ping

```
$ ping -D -c 1 -s 1472 1.1.1.1         macOS: -D sets DF
1480 bytes from 1.1.1.1: icmp_seq=0 ttl=54 time=12.832 ms

$ ping -D -c 1 -s 1473 1.1.1.1
ping: sendto: Message too long
```

```
1472 data + 8 ICMP header + 20 IP header = 1500 = the MTU: fits
1473 data + 28                          = 1501: refused
```

**Why "1480 bytes from" and not 1500:** ping counts the reply *without* its 20-byte IP header, so 1472 data + 8 ICMP header = 1480. The packet on the wire was 1500.

**On Linux** the flag is `-M do`, and ping prints `data(whole packet)` first:

```
$ ping -M do -s 1500 1.1.1.1
PING 1.1.1.1 (1.1.1.1) 1500(1528) bytes of data.     1500 + 8 + 20 = 1528 > 1500
ping: sendmsg: Message too long

$ ping -M do -s 1472 1.1.1.1
PING 1.1.1.1 (1.1.1.1) 1472(1500) bytes of data.
1480 bytes from 1.1.1.1: icmp_seq=1 ttl=59 time=11.8 ms
```

`-M` means something else on macOS (an ICMP message type), so `ping -M do` there fails with `ping: invalid message: 'd'`.

**Why ICMP measures the UDP limit:** both headers are 8 bytes. A ping with `-s 1472` working and `-s 1473` failing says exactly that a 1472-byte UDP payload fits and a 1473-byte one doesn't.

## Socket options: reaching below the net package

The `net` package has no "don't fragment" switch. Every socket is a file descriptor in the kernel, and the kernel has one generic call for per-socket settings, `setsockopt(fd, level, option, value)`. `net.Dialer` (and `net.ListenConfig`) can run your code on the new socket before it's used:

```go
dialer := net.Dialer{Control: dontFragment}
conn, err := dialer.Dial("udp4", os.Args[1]) // "udp4": DF is an IPv4 header bit

func dontFragment(network, address string, c syscall.RawConn) error {
	var opErr error
	err := c.Control(func(fd uintptr) { // lends the raw fd for the duration of the func
		// level IPPROTO_IP = an IP-layer setting; option IP_DONTFRAG; value 1 = on
		opErr = unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_DONTFRAG, 1)
	})
	if err != nil {
		return err // couldn't get the fd at all
	}
	return opErr // setsockopt failed; returning it fails the Dial
}
```

`Control` plus `RawConn` is the general escape hatch: socket buffer sizes, `SO_REUSEPORT`, TTL and DSCP marking all go through it.

With and without DF, toward an internet address:

```
DF=false size=1473 err=<nil>                                 ← accepted: the kernel will fragment
DF=true  size=1472 err=<nil>
DF=true  size=1473 err=…sendto: message too long             ← refused instead
```

**`golang.org/x/sys/unix`, not `syscall`.** The `syscall` package doesn't define `IP_DONTFRAG`; the first draft hard-coded its value, `28`. `go doc syscall` says new code should prefer `golang.org/x/sys`, which has the real name (`unix.IP_DONTFRAG = 0x1c = 28`). The `golang.org/x/...` packages are the Go team's own sub-repositories: maintained like the standard library but shipped separately, without the strict Go 1 compatibility promise. Go itself vendors them (`$(go env GOROOT)/src/vendor/golang.org/x/` holds `crypto`, `net`, `sys`, `text`). Others worth knowing: `x/net` (ICMP, raw IP), `x/crypto` (SSH), `x/sync` (`errgroup`), and `x/exp`, where `slices` and `maps` started. `syscall.RawConn` stays in the signature because that's the type `net.Dialer.Control` is declared with.

**The dependency goes in `go.mod` and `go.sum`.** `go get golang.org/x/sys` adds the `require` line. It should *not* say `// indirect`, since this code imports it directly; `go mod tidy` fixes that. `go.sum` records the module's checksums and is committed alongside.

**Linux is different.** It has no `IP_DONTFRAG`; it uses `IP_MTU_DISCOVER` with the value `IP_PMTUDISC_DO`, and it can report the path MTU it learned via `getsockopt(IP_MTU)`. A portable version would put the option in `dontfrag_darwin.go` and `dontfrag_linux.go`: the `_darwin` / `_linux` suffix makes Go compile only the matching file.

## One probe

```go
func fits(conn net.Conn, payload []byte) (bool, error) {
	_, err := conn.Write(payload)
	switch {
	case err == nil:
		return true, nil // went out whole
	case errors.Is(err, unix.EMSGSIZE):
		return false, nil // "message too long": refused instead of fragmented
	default:
		return false, err // anything else is a real problem, not an answer
	}
}
```

The verdict comes back **synchronously** from `Write`: the kernel checks the size against the route's MTU before sending anything, so a probe takes microseconds. The search allocates one buffer of `maxPayload` bytes and passes `buf[:mid]`, instead of allocating a new buffer for every probe.

## The binary search

```go
buf := make([]byte, maxPayload)
lo, hi := 0, maxPayload+1    // unknown sizes: [lo, hi)
for lo < hi {                // while the unknown zone isn't empty
	mid := lo + (hi-lo)/2    // round down → mid < hi → mid is unknown
	ok, err := fits(conn, buf[:mid])
	...
	if ok {
		lo = mid + 1         // mid joins "fits"; the unknown zone starts after it
	} else {
		hi = mid             // mid joins "too big"; it's the new first too-big size
	}
}
largest := lo - 1            // lo == hi == the first too-big size
```

About 16 probes instead of ~1500 counting up one at a time.

**The search range.** IPv4's total-length field is 16 bits, so no packet exceeds 65535 bytes including headers: `maxPayload = 65535 − 20 − 8 = 65507`. That's why the first probe is 32754. `hi` starts at `maxPayload + 1`, a size that doesn't exist, meaning "even the biggest payload fits"; if the loop ended there, `largest` would be `maxPayload`.

**The mental model: three zones.**

```
size:   0 1 2 3 4 5 6 7 8 9 …
        [ fits ][ unknown ][ too big ]
                 ↑         ↑
                 lo        hi
```

Each probe takes one size from the unknown zone and moves it to the side it belongs to; when the zone is empty, the border is the answer. **The one rule: `mid` must be an unknown size.** Probe something already known and nothing changes, so the loop never ends.

**Round down or round up.** There are two standard forms, and the rounding must match which edge is "known":

```go
// round down: unknown zone [lo, hi); hi is known too big, lo is unknown
mid := lo + (hi-lo)/2        // can land on lo, never on hi
if fits { lo = mid + 1 } else { hi = mid }
// answer: lo - 1  (lo is the first too-big size)

// round up: unknown zone (lo, hi]; lo is known to fit, hi is unknown
mid := lo + (hi-lo+1)/2      // can land on hi, never on lo
if fits { lo = mid } else { hi = mid - 1 }
// answer: lo  (lo is the last size that fits)
```

Round **away** from the known edge; each update moves an edge onto or past `mid`. Check it with neighbors, `lo = 5, hi = 6`: there's one unknown size and two possible answers, and one probe must settle it.

This wheel uses round down, the standard library's form. The loop inside `sort.Search` is the same:

```go
for i < j {
	h := int(uint(i+j) >> 1) // avoid overflow when computing h
	if !f(h) {
		i = h + 1
	} else {
		j = h
	}
}
```

`lo + (hi-lo)/2` instead of `(lo+hi)/2` is the overflow-safe way to write the middle. With 64-bit `int` and sizes under 65536 it can't overflow here, but it's the habit. `sort.Search` itself isn't used because its callback returns only a `bool`, while `fits` can fail with a real error.

## Bugs on the way

**Mixing the two forms hangs.** Round-down `mid` with round-up updates (`lo = mid`, `hi = mid - 1`) worked on this network by luck. Simulated against other MTU limits:

```
limit  1472: result 1472 in 16 probes
limit  1352: result 1352 in 16 probes
limit  1400: STUCK at lo=1399 hi=1400
limit  1452: STUCK at lo=1452 hi=1453     mid = 1452 = lo → fits → lo = 1452 → no change
```

**`lo = mid - 1` runs away.** `lo` moved *below* `mid` after a fit, so the unknown zone grew back and the same size was probed forever, until the kernel ran out of send buffer:

```
probe  1472 bytes: fits
probe  1472 bytes: fits
probe  1472 bytes: fits
write udp4 …->192.0.2.1:9: write: no buffer space available
```

**Swapped labels.** `ok` printed "too big", so the output read `1472 bytes: too big` / `1473 bytes: fits`, which is backwards. The search was right; the log lied.

**Naming a variable `max`.** `max` and `min` are built-in functions since Go 1.21, so `max := lo - 1` shadows one, the same trap as `len` in [tlv](../tlv) and `time` in [tcping](../tcping).

## Two limits, one error

On loopback the search stops at **9216**, but `route -n get 127.0.0.1` says the loopback MTU is **16384**. That's the macOS UDP send cap, `net.inet.udp.maxdgram = 9216` (see [udpecho](../udpecho)), and it returns the *same* `EMSGSIZE`. So "message too long" can mean either limit, and the tool can't tell which one it hit by the error alone. It checks instead:

```go
if limit, err := unix.SysctlUint32("net.inet.udp.maxdgram"); err == nil && largest == int(limit) {
	fmt.Printf("not the MTU: macOS send limit net.inet.udp.maxdgram %d bytes\n", limit)
}
```

**ICMP can interrupt a loopback probe.** Nothing listens on `127.0.0.1:9`, so each probe that fits makes your kernel send back ICMP "port unreachable", and a dialed UDP socket can report that on a *later* `Write`:

```
write udp4 127.0.0.1:62977->127.0.0.1:9: write: connection refused
```

A normal run sends only ~16 probes and didn't hit it in five tries; the runaway loop above sent hundreds and did. To rule it out, probe an address that stays silent (`192.0.2.1`), or one that accepts the probes, such as the udpecho server on `127.0.0.1:9001`.

## What it can't see

It finds the MTU **your kernel knows** for the route:
- **Your own link:** `en0`'s 1500, a VPN tunnel's 1380, loopback's limit.
- **A smaller MTU deeper in the path**, but only after the kernel learned it from an ICMP "fragmentation needed". The kernel caches that per destination; `route -n get <ip>` shows the MTU in use.

A too-big DF probe that leaves your machine and is dropped by a router further along gives no synchronous error. Finding that limit needs listening for the ICMP replies, or a cooperating server that echoes back what arrives, such as the udpecho server.
