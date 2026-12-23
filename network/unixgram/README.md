# unixgram

A Unix domain datagram echo server and client (`"unixgram"` / `SOCK_DGRAM`). Like [udpecho](../udpecho), one `PacketConn` receives discrete datagrams from everyone with `ReadFrom` and replies with `WriteTo`. Unlike UDP, there are no ephemeral ports—so a client that wants replies must bind its own socket path—and `Close()` never unlinks a `"unixgram"` socket file.

## Run

```sh
go run ./network/unixgram/server        # terminal 1
go run ./network/unixgram/client        # terminal 2
```

Server output:

```
2026/12/22 21:33:49 listening on /tmp/unixgram/server.sock
2026/12/22 21:33:49 received "ping" from /tmp/unixgram/client-63914.sock
2026/12/22 21:33:49 received "ping" from /tmp/unixgram/client-63914.sock
2026/12/22 21:33:49 received "ping" from /tmp/unixgram/client-63914.sock
```

Client output:

```
2026/12/22 21:33:49 reply 1: "ping" from /tmp/unixgram/server.sock
2026/12/22 21:33:49 reply 2: "ping" from /tmp/unixgram/server.sock
2026/12/22 21:33:49 reply 3: "ping" from /tmp/unixgram/server.sock
```

After the client exits, `ls -l /tmp/unixgram` shows only `server.sock`; the client's `defer os.Remove(clientSock)` removed `client-63914.sock`.

## Why a naive `net.Dial("unixgram", ...)` client hangs

Start with the exact same client pattern that worked in [udpecho](../udpecho):

```go
conn, err := net.Dial("unixgram", serverSock)
if err != nil {
	log.Fatal(err)
}
defer conn.Close()

conn.Write([]byte("ping"))
conn.Read(buf) // hangs forever
```

The send succeeds, the server receives `"ping"`, and the reply immediately fails:

```
server:
  2026/12/22 21:33:49 received "ping" from <nil>
  2026/12/22 21:33:49 reply to <nil> failed: write unixgram /tmp/unixgram/server.sock: invalid argument

client:
  2026/12/22 21:33:49 sent ping, waiting for reply...
```

With UDP, `net.Dial("udp", "127.0.0.1:9001")` causes the kernel to auto-assign an ephemeral local port (such as `127.0.0.1:61730`), giving the server a return address. Unix domain sockets have no ports. Calling `net.Dial("unixgram", serverSock)` never binds a local path, so the client is unnamed:

1. The kernel delivers `"ping"` with an empty source path (`sun_path == ""`).
2. Go's `UnixConn.ReadFrom` returns `addr == nil`.
3. Passing `nil` into `pc.WriteTo(buf[:n], addr)` fails the `*net.UnixAddr` type check inside `net/unixsock.go` and returns `syscall.EINVAL` (`invalid argument`).
4. The client has no return address to receive anything on and waits forever in `Read`.

The fix is for the client to bind its own socket path—just like the server—using the PID so concurrent clients don't collide:

```go
clientSock := fmt.Sprintf("%s/client-%d.sock", sockDir, os.Getpid())
pc, err := net.ListenPacket("unixgram", clientSock)
if err != nil {
	log.Fatal(err)
}
defer os.Remove(clientSock)
defer pc.Close()

serverAddr := &net.UnixAddr{Name: serverSock, Net: "unixgram"}
```

If you want a connected client that pins one peer (the same duality shown in [udpecho](../udpecho)), `net.DialUnix("unixgram", laddr, raddr)` binds `laddr` and connects to `raddr` in one call.

## Message boundaries vs. `"unix"` streams

The client sends `"ping"` three times in a tight loop before calling `ReadFrom` once:

```go
for i := 0; i < 3; i++ {
	if _, err := pc.WriteTo([]byte("ping"), serverAddr); err != nil {
		log.Fatal(err)
	}
}
```

With a streaming `"unix"` socket ([unixecho](../unixecho)), three rapid writes can coalesce in the kernel buffer and arrive as one `"pingpingping"` read. With `"unixgram"`, all three stay separate datagrams and come back as three `"ping"` replies. Unlike UDP over a network, local `"unixgram"` datagrams stay ordered and are not silently dropped in transit—though on macOS, default datagram limits are small (`net.local.dgram.maxdgram = 2048`, `net.local.dgram.recvspace = 4096`).

## `Close()` does not unlink `"unixgram"` sockets

In [unixecho](../unixecho), `UnixListener.Close()` unlinks the socket file on a normal return. For `"unixgram"`, `net.ListenPacket` returns a `*net.UnixConn`, whose `Close()` **never** unlinks the path. Both server and client therefore schedule `os.Remove` explicitly:

```go
// close runs first, then remove
// UnixConn.Close never unlinks the socket file
defer os.Remove(sockPath)
defer pc.Close()
```

Because `defer` runs LIFO (last in, first out), `pc.Close()` closes the file descriptor first and `os.Remove(sockPath)` removes the directory entry second. The server still removes any stale `server.sock` on startup because `Ctrl-C` (`SIGINT`) or `SIGKILL` skips `defer` entirely.

## Permissions inside a `0700` directory

Notice that `server/main.go` sets `0o700` on `/tmp/unixgram` and omits `os.Chmod(..., 0o600)` on `server.sock`:

```
$ ls -ld /tmp/unixgram /tmp/unixgram/server.sock
drwx------@ 3 tianbo  wheel  96 Dec 22 21:33 /tmp/unixgram
srwxr-xr-x@ 1 tianbo  wheel   0 Dec 22 21:33 /tmp/unixgram/server.sock
```

A parent directory's permissions are not inherited by files created inside it—with `umask 0022`, `server.sock` still gets `0755` (`srwxr-xr-x`), and a regular file inside a `0700` directory still gets `0644`. Even so, no other user can reach `server.sock` because the kernel checks `x` (traverse) on every directory in the path first, and `drwx------` blocks them at the gate. Calling `os.Chmod` on the socket file itself is defense-in-depth inside a `0700` folder, and required only when the socket lives in a shared directory (such as `/tmp` or `/var/run`).

## Not here yet

- **Sequenced packets (`"unixpacket"` / `SOCK_SEQPACKET`)**: connection-oriented like `"unix"` while keeping message boundaries like `"unixgram"` (Linux and some BSDs; unsupported on macOS).
- **Peer credentials** (`LOCAL_PEERCRED` / `LOCAL_PEERPID` on macOS, `SO_PEERCRED` on Linux) to authenticate the connecting process by kernel-verified UID, GID, and PID.
