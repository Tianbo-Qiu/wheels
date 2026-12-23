# unixcreds

A Unix domain stream server that authenticates local callers using Linux's `SO_PEERCRED` socket option. Because both peers share one kernel, the server asks the kernel directly for the connecting process's PID, UID, and GID—without the client sending a password, token, or even a single byte.

## Run

On Linux:

```sh
go run ./network/unixcreds/server                       # terminal 1 (as ubuntu, uid=1000)

nc -U /tmp/unixcreds/server.sock                        # terminal 2: same user → allowed
sudo nc -U /tmp/unixcreds/server.sock                   # root (uid=0) → denied
sudo -u nobody nc -U /tmp/unixcreds/server.sock         # nobody (uid=65534) → denied
```

Client output:

```
$ nc -U -w 1 /tmp/unixcreds/server.sock < /dev/null
welcome pid=94924 uid=1000 gid=1000

$ sudo nc -U -w 1 /tmp/unixcreds/server.sock < /dev/null
access denied

$ sudo -u nobody nc -U -w 1 /tmp/unixcreds/server.sock < /dev/null
access denied
```

Server log:

```
2026/12/23 09:52:12 listening on /tmp/unixcreds/server.sock (server uid=1000)
2026/12/23 09:52:13 allowed: welcome pid=94924 uid=1000 gid=1000
2026/12/23 09:52:13 denied: pid=94927 uid=0 gid=0
2026/12/23 09:52:13 denied: pid=94930 uid=65534 gid=65534
```

## How `SO_PEERCRED` works

When the client calls `connect()`, the kernel snapshots the caller's `Pid`, `Uid`, and `Gid` from its own process table onto the socket. An unprivileged client cannot forge those fields.

Because Go's generic `net.Conn` interface does not expose raw socket options, `main` type-asserts `conn.(*net.UnixConn)` and drops down to the raw file descriptor through `SyscallConn`:

```go
func peerCred(c *net.UnixConn) (*unix.Ucred, error) {
	// borrows the raw fd without dup() or breaking Go's netpoller
	raw, err := c.SyscallConn()
	if err != nil {
		return nil, err
	}

	var cred *unix.Ucred
	var sockErr error
	// Control keeps the fd open while getsockopt(SO_PEERCRED) queries the kernel
	if err := raw.Control(func(fd uintptr) {
		cred, sockErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return nil, err
	}

	return cred, sockErr
}
```

Three Go details in that helper matter:

- **`SyscallConn()` instead of `c.File()`:** `c.File()` duplicates the descriptor (`dup`) and switches the underlying socket to blocking mode, knocking it out of Go's non-blocking netpoller. `SyscallConn()` borrows the existing descriptor safely.
- **`raw.Control(func(fd uintptr) { ... })`:** Go prevents concurrent `Close()` from freeing and reusing `fd` while your callback runs.
- **Two error variables (`err` and `sockErr`):** `raw.Control` returns `err` if the socket was already closed before the callback ran; `sockErr` captures any error from `GetsockoptUcred` itself.

## `SO_PEERCRED` vs. filesystem permissions

In [unixecho](../unixecho), we locked down the socket with `0o700` / `0o600` so other users were blocked before `connect()`. Here we deliberately open the directory (`0o755`) and socket (`0o666`) so `nobody` and `root` can reach `Accept()`, letting the server inspect `cred.Uid` itself:

```go
if cred.Uid != uint32(os.Getuid()) {
	log.Printf("denied: pid=%d uid=%d gid=%d", cred.Pid, cred.Uid, cred.Gid)
	_, _ = c.Write([]byte("access denied\n"))
	return
}
```

Two differences show up immediately:

- **Even `root` (`uid=0`) is denied** unless you explicitly allow `uid == 0`. With `0o600` filesystem permissions alone, `root` bypasses permission checks.
- **Per-user identity without passwords:** Services like PostgreSQL (`peer` authentication), `systemd`, and D-Bus use this to map each local OS user to their own account or policy on one shared socket.

### Bug caught while building: `os.Getegid()` vs. `os.Getuid()`

The first draft of the check compared `cred.Uid != uint32(os.Getegid())` (effective **group** ID instead of user ID). It happened to pass for `ubuntu` only because `ubuntu`'s UID (`1000`) and GID (`1000`) are the same number. On macOS (`uid=501`, `gid=20` for `staff`) or any Linux user whose UID differs from their primary GID, it would lock out the server's own user.

## Build tags and macOS (`LOCAL_PEERCRED` / `LOCAL_PEERPID`)

Line 1 of `server/main.go` carries `//go:build linux` so `go vet ./...` on macOS skips this Linux-only file cleanly (`unix.SO_PEERCRED` and `unix.GetsockoptUcred` only exist on Linux).

To support macOS alongside Linux without `//go:build` comments, define a small shared struct in `main.go` and split `peerCred` across `creds_linux.go` and `creds_darwin.go` (Go selects `*_linux.go` and `*_darwin.go` automatically by filename suffix). On macOS, credentials live under `unix.SOL_LOCAL` and are split across two `getsockopt` calls:

```go
// macOS: UID + supplementary group list (Groups[0] is primary GID)
u, err := unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)

// macOS: peer PID is a separate socket option
pid, err := unix.GetsockoptInt(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERPID)
```

## Not here yet

- **Group-based authorization** (`os/user.LookupId` + `User.GroupIds` to allow any member of an admin group, as in Chapter 7's `ch07/creds`).
- **Passing open file descriptors** (`SCM_RIGHTS` via `WriteMsgUnix` / `ReadMsgUnix`), the other local-only kernel feature on `AF_UNIX`.
