# stopwait

Reliable, in-order byte transfer over raw UDP. Raw UDP gives framed datagrams and a checksum, as [udpecho](../udpecho) showed, but packets can vanish, duplicate, or arrive late without warning either side. This wheel builds reliability from scratch with four small mechanisms, each earned by forcing a failure on localhost:

- Read deadline and retries recover from a lost data packet.
- A 4-byte sequence number lets the receiver drop duplicate payloads while still re-acknowledging them when an ACK is lost.
- Checking the echoed sequence number under a single fixed deadline stops a late ACK from fooling the sender into skipping a chunk.
- Lingering briefly after EOF lets the receiver re-acknowledge a retried EOF when the final ACK is lost.

Unlike TFTP ([RFC 1350](https://www.rfc-editor.org/rfc/rfc1350)), there are no opcodes, no null-terminated mode strings, no port switching, and no 512-byte magic EOF rule. Separating the two roles into sender and receiver also makes upload and download the same mechanism: whichever machine pushes bytes runs the sender, and whichever receives them runs the receiver.

## Run

The receiver writes received bytes to `stdout` and logs to `stderr`, so Unix redirection handles files without extra flags. Feeding [mtuprobe/README.md](../mtuprobe/README.md) (16,055 bytes) splits cleanly into 16 data chunks (`seq 0` through `seq 15`) plus one 0-byte EOF (`seq 16`), 17 datagrams in total:

```sh
# normal transfer
go run ./network/stopwait/receiver > /tmp/out.md                                  # terminal 1
go run ./network/stopwait/sender < network/mtuprobe/README.md                     # terminal 2
diff network/mtuprobe/README.md /tmp/out.md                                       # empty = byte-for-byte identical

# inject each failure mode on localhost
go run ./network/stopwait/receiver -drop-data 3 > /tmp/out.md                     # lost data
go run ./network/stopwait/receiver -drop-ack 3 > /tmp/out.md                      # lost ACK
go run ./network/stopwait/receiver -delay-ack 3 -drop-data 5 > /tmp/out.md        # late ACK + lost next chunk
go run ./network/stopwait/receiver -drop-ack 17 > /tmp/out.md                     # lost final ACK (EOF)
```

Localhost almost never drops UDP packets, so the receiver carries three fault-injection flags. Their counter `seen` counts wire arrivals (1st, 2nd, 3rd datagram received; `0` disables a flag), not chunk sequence numbers. If `-drop-data` matched `seq` instead of arrival count, every retry of that chunk would be dropped in an infinite loop; counting arrivals drops `#3` once and lets its retry (`#4`) pass.

## Wire format and chunk size

Because data flows only from sender to receiver and acknowledgements flow only back, neither packet needs a type byte:

```
data:  [ 4-byte big-endian uint32 seq ][ 0..1024 bytes payload ]   // 0-byte payload = EOF
ack:   [ 4-byte big-endian uint32 seq ]
```

Each data datagram carries at most 1024 bytes of payload plus 4 bytes of header (1028 bytes of UDP payload, 1056 bytes with UDP and IPv4 headers). That stays well below Ethernet's 1472-byte unfragmented UDP payload limit measured in [mtuprobe](../mtuprobe).

UDP has no `FIN` or connection close, so the sender signals end of stream with a 4-byte header and 0 bytes of payload. Unlike TFTP's rule that any packet shorter than 512 bytes ends the transfer (which still needs a trailing 0-byte packet whenever a file is an exact multiple of 512), an explicit 0-byte payload works the same way for every size, including an empty file:

```
$ go run ./network/stopwait/receiver > /tmp/empty
2026/12/13 09:42:27 listening on 127.0.0.1:9001
2026/12/13 09:42:28 EOF received, lingering 2s
2026/12/13 09:42:30 done

$ go run ./network/stopwait/sender < /dev/null
2026/12/13 09:42:28 seq 0 sent EOF, done
```

## Lost data: deadline and retry

Start with the naive loop: send a chunk, block in `conn.Read` for an ACK, then send the next chunk. Run the receiver with `-drop-data 3` and both processes hang forever. The receiver waits for a chunk that will never be sent, and the sender waits for an ACK that will never come.

The fix is a read deadline and a bounded retry loop. When 500 ms pass with no ACK, the sender assumes the datagram was lost and transmits the same bytes again:

```
sender                         receiver
  | --- seq=2 (1024 B) ------> |   #3 DROP data (1028 bytes)
  |     (500 ms timeout)       |
  | --- seq=2 (1024 B) ------> |   #4 seq=2 received 1024 bytes
  | <----------- ACK(2) ------ |
  | --- seq=3 (1024 B) ------> |   #5 seq=3 received 1024 bytes
```

```go
func sendChunk(conn net.Conn, data []byte) error {
	ack := make([]byte, 16)
	seq := binary.BigEndian.Uint32(data[:headerSize])
	for attempt := 1; attempt <= maxRetries; attempt++ {
		if _, err := conn.Write(data); err != nil {
			return err
		}
		err := waitAck(conn, seq, ack) // stop and wait for matching ACK before next chunk
		switch {
		case err == nil:
			return nil
		case errors.Is(err, os.ErrDeadlineExceeded):
			log.Printf("timeout on ACK (attempt %d/%d), retrying", attempt, maxRetries)
		default:
			return err // real error (such as ICMP connection refused); stop retrying
		}
	}
	return fmt.Errorf("no ACK after %d attempts", maxRetries)
}
```

Verified with `-drop-data 3` (`diff` identical, 16,055 bytes):

```
receiver:
  #2 seq=1 received 1024 bytes
  DROP data #3 (1028 bytes)
  #4 seq=2 received 1024 bytes
  #5 seq=3 received 1024 bytes

sender:
  seq 1 sent 1024 bytes
  timeout on ACK (attempt 1/5), retrying
  seq 2 sent 1024 bytes
  seq 3 sent 1024 bytes
```

Recovering from loss by acknowledging arrivals and automatically retransmitting timed-out packets is called Automatic Repeat reQuest (ARQ). Its alternative is Forward Error Correction (FEC), which sends extra parity data up front so the receiver can rebuild lost packets without waiting for a round trip (common in live audio, video, and radio links).

Keeping only one packet in flight at a time makes this stop-and-wait ARQ. It is the simplest ARQ protocol, but throughput is capped at one chunk per round-trip time: on a 100 ms link, 1024 bytes every 0.1 s is only 10,240 bytes/s (~10 KB/s) no matter how fast the link is. Faster protocols keep a window of N packets in flight: Go-Back-N rewinds and resends from the first missing packet, while Selective Repeat buffers out-of-order arrivals and resends only what went missing, which is how TCP with SACK and QUIC ([RFC 9000](https://www.rfc-editor.org/rfc/rfc9000)) work.

## Lost ACK: sequence numbers and duplicate re-ACK

Now flip which direction drops a packet. The data arrives, the receiver writes it to `stdout`, and the ACK disappears on the way back. Without sequence numbers, the sender times out and resends the same chunk, and the receiver has no way to know it already wrote those bytes. Both sides print `done` and exit 0, while `diff` reports 1024 duplicated bytes — silent corruption.

Stamping every chunk with an incrementing `seq` (`0, 1, 2, …`) lets the receiver track `expect`, the next sequence number it needs:

```
sender                         receiver (expect = 2)
  | --- seq=2 (1024 B) ------> |   seq == 2: write payload, expect = 3
  | <-- ACK(2) (dropped) ----- |   #3 seq=2 DROP ACK
  |     (500 ms timeout)       |
  | --- seq=2 (1024 B) ------> |   #4 seq=2 < 3: skip write, still send ACK(2)
  | <----------- ACK(2) ------ |
  | --- seq=3 (1024 B) ------> |   #5 seq=3 == 3: write payload, expect = 4
```

```go
		switch {
		case seq == expect: // new chunk in order: write it and advance expect
			if len(payload) > 0 {
				if _, err := os.Stdout.Write(payload); err != nil {
					log.Fatal(err)
				}
				log.Printf("#%d seq=%d received %d bytes", seen, seq, len(payload))
			}
			expect++
		case seq < expect: // duplicate (earlier ACK was lost): skip write, still re-ACK below
			log.Printf("#%d seq=%d duplicate (expect=%d), re-ACKing", seen, seq, expect)
		default: // seq > expect: out of order, ignore
			log.Printf("#%d seq=%d unexpected (expect=%d), ignoring", seen, seq, expect)
			continue
		}
```

The subtle rule is in the second case: on a duplicate, drop the payload, never the ACK. If the receiver ignored duplicates silently, the sender would keep retrying `seq=2` until it gave up.

Verified with `-drop-ack 3` (`diff` identical, 16,055 bytes):

```
receiver:
  #3 seq=2 received 1024 bytes
  #3 seq=2 DROP ACK
  #4 seq=2 duplicate (expect=3), re-ACKing
  #5 seq=3 received 1024 bytes

sender:
  seq 1 sent 1024 bytes
  timeout on ACK (attempt 1/5), retrying
  seq 2 sent 1024 bytes
  seq 3 sent 1024 bytes
```

## Delayed ACK: matching seq under one fixed deadline

A packet does not have to be dropped to break a naive sender; arriving late is enough. Run `-delay-ack 3 -drop-data 5` so `ACK(2)` is delayed by 700 ms (longer than the 500 ms timeout) and the first attempt at `seq=3` is dropped:

```
t = 0 ms     sender sends seq=2  →  receiver writes seq=2, schedules ACK(2) for t=700ms
t = 500 ms   sender times out, resends seq=2
t = 501 ms   receiver sees duplicate seq=2, immediately sends ACK(2)
t = 502 ms   sender gets ACK(2), advances to seq=3 and sends it
t = 503 ms   #5 DROP data (seq=3 lost); sender waits up to t=1003ms for ACK(3)
t = 700 ms   delayed ACK(2) finally arrives!
```

Before the sender checked the echoed sequence number, that late `ACK(2)` satisfied `conn.Read` at `t = 700 ms`. The sender mistook it for `ACK(3)` and jumped straight to `seq=4`. The receiver was still waiting for `expect=3`, ignored all five retries of `seq=4`, and the sender died with `no ACK after 5 attempts`.

The fix lives in `waitAck`: set the read deadline once before the loop, then discard any ACK whose sequence number does not match `expect`:

```go
func waitAck(conn net.Conn, expect uint32, ack []byte) error {
	// set deadline once so late ACKs cannot push the timeout back
	if err := conn.SetReadDeadline(time.Now().Add(ackTimeout)); err != nil {
		return err
	}

	for {
		n, err := conn.Read(ack)
		if err != nil {
			return err
		}
		if n < headerSize {
			log.Printf("malformed ACK (%d bytes), ignoring", n)
			continue
		}
		seq := binary.BigEndian.Uint32(ack[:headerSize])
		if seq != expect { // stale (seq < expect) or bogus (seq > expect): keep waiting
			log.Printf("unexpected ACK seq %d (expect %d), ignoring", seq, expect)
			continue
		}
		return nil
	}
}
```

Setting the deadline outside the `for` loop matters. Resetting it after every ignored packet would let a stream of stray or delayed ACKs stretch one 500 ms timeout indefinitely. The log calls any mismatch an "unexpected ACK" rather than "stale ACK" because `seq != expect` rejects both late packets (`seq < expect`) and impossible future ones (`seq > expect`).

Verified with `-delay-ack 3 -drop-data 5` (`diff` identical, 16,055 bytes):

```
receiver:
  #3 seq=2 received 1024 bytes
  #3 seq=2 DELAY ACK 700ms
  #4 seq=2 duplicate (expect=3), re-ACKing
  DROP data #5 (1028 bytes)
  sending delayed ACK seq=2
  #6 seq=3 received 1024 bytes

sender:
  seq 1 sent 1024 bytes
  timeout on ACK (attempt 1/5), retrying
  seq 2 sent 1024 bytes
  unexpected ACK seq 2 (expect 3), ignoring
  timeout on ACK (attempt 1/5), retrying
  seq 3 sent 1024 bytes
```

## Lost final ACK: linger and the Two Generals' Problem

One last edge case waits at the very end of the file. On the 16,055-byte test file, arrival `#17` is the 0-byte EOF (`seq=16`). If the receiver exits as soon as it processes EOF and `ACK(16)` is lost on the wire (`-drop-ack 17`), the receiver closes port 9001. When the sender retries EOF 500 ms later, the kernel bounces an ICMP port unreachable back to the dialed UDP socket (the same error examined in [udpecho](../udpecho)):

```
2026/12/13 09:28:48 seq 15 sent 695 bytes
2026/12/13 09:28:49 timeout on ACK (attempt 1/5), retrying
2026/12/13 09:28:49 read udp 127.0.0.1:55196->127.0.0.1:9001: read: connection refused
exit status 1
```

`diff` was already clean — the receiver had every byte — yet the sender exited with an error.

Adding "an ACK for the ACK" cannot eliminate this case: whichever message goes last can always be lost, leaving its sender unsure whether the peer received it. That impossibility result is the Two Generals' Problem.

The practical fix is to stay open briefly after EOF instead of exiting at once. Any retransmitted EOF flows through the receiver's normal duplicate path and gets re-ACKed, and the receiver exits once the sender has been quiet for `linger` (2 s, four times `ackTimeout`):

```go
	eof := false
	for {
		if eof { // exit only after 2s of silence (sender must have received our ACK)
			if err := pc.SetReadDeadline(time.Now().Add(linger)); err != nil {
				log.Fatal(err)
			}
		}
		n, addr, err := pc.ReadFrom(buf)
		if eof && errors.Is(err, os.ErrDeadlineExceeded) {
			log.Print("done")
			return
		}
		// ...normal receive and ACK handling...

		if len(payload) == 0 && !eof { // 0-byte payload = EOF; enter linger instead of returning
			eof = true
			log.Printf("EOF received, lingering %s", linger)
		}
	}
```

TCP uses this same idea in its `TIME_WAIT` state ([RFC 9293](https://www.rfc-editor.org/rfc/rfc9293)): the side that sends the final ACK stays around long enough to re-ACK a retransmitted `FIN` if that final ACK is lost.

Verified with `-drop-ack 17` (`diff` identical, 16,055 bytes, both sides exit 0):

```
receiver:
  #16 seq=15 received 695 bytes
  #17 seq=16 DROP ACK
  EOF received, lingering 2s
  #18 seq=16 duplicate (expect=17), re-ACKing
  done

sender:
  seq 15 sent 695 bytes
  timeout on ACK (attempt 1/5), retrying
  seq 16 sent EOF, done
```

Lingering solves a dropped final ACK, not a crashed receiver. If the receiver crashes mid-transfer, the sender fails fast with `connection refused` or times out after 5 attempts and knows the transfer did not finish. If the receiver crashes right after writing the last byte and before `ACK(EOF)` reaches the sender, the sender still reports failure even though the data landed. Transport protocols cannot close that final window; applications handle it by writing to a temporary file, renaming atomically on EOF, and making uploads safe to retry (idempotent).

## Go details and bugs along the way

Reusing `buf` across `ReadFrom` calls cannot leak stale bytes through `payload := buf[headerSize:n]`. Each `ReadFrom(buf)` overwrites `buf[0:n]` with the fresh datagram and returns its exact length `n`; leftover bytes from a larger earlier packet sit in `buf[n:]`, which `:n` excludes (and for a 4-byte EOF packet, `buf[4:4]` has length 0). The real bug caught while building Step 3 was writing `os.Stdout.Write(buf[:n])` instead of `payload`, which leaked the 4-byte `seq` header into the output file on every chunk.

`os.Stdin.Read` and UDP `conn.Read` follow different error patterns. A file or pipe `io.Reader` can return `n > 0` alongside `io.EOF` on the final chunk, so the sender handles `n > 0` before checking `errors.Is(err, io.EOF)`. A UDP `Read` wraps one `recvfrom` syscall and has no `io.EOF`: it returns either a datagram (`n >= 0, err == nil`) or an error (`n == 0, err != nil`), so `waitAck` checks `if err != nil` first.

In the `-delay-ack` goroutine, capturing `pc`, `delayedAck`, `addr`, and `seq` directly in `go func() { ... }()` is safe because none of them are reassigned after `go` starts (and since Go 1.22, loop-scoped variables are per-iteration). The only copy that matters is `delayedAck := make([]byte, headerSize)` instead of reusing `ack`: passing a slice as a function parameter copies only its header, not the underlying bytes that the next loop iteration overwrites.

## Not here yet

- Sliding windows (Go-Back-N or Selective Repeat) to keep many chunks in flight at once.
- Adaptive timeouts computed from measured RTT instead of a fixed 500 ms.
- Congestion control to back off when loss signals a full router queue rather than retrying blindly.
- Multiple concurrent senders, which requires keying `expect` and `eof` state per peer address or connection ID.
