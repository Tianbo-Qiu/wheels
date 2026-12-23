# unixecho

A local-only echo server over a Unix domain streaming socket (`"unix"` / `SOCK_STREAM`). It uses the exact same `net.Listener`, `Accept`, and `io.Copy` loop as [tcpecho](../tcpecho), except the address is a filesystem path instead of an IP and port, and the kernel copies bytes directly between socket buffers in RAM.

Because the address lives in the filesystem, two concerns appear that TCP never has: stale socket files left behind after `Ctrl-C` or a crash, and filesystem permissions controlling who on the machine can connect.

## Run

```sh
go run ./network/unixecho/server        # terminal 1
nc -U /tmp/unixecho/echo.sock           # terminal 2: type lines, they come back
```

Inspect the directory and socket while the server is running:

```
$ ls -ld /tmp/unixecho /tmp/unixecho/echo.sock
drwx------@ 3 tianbo  wheel  96 Dec 22 20:47 /tmp/unixecho
srw-------@ 1 tianbo  wheel   0 Dec 22 20:47 /tmp/unixecho/echo.sock
```

The leading `s` marks a socket node, and its size is always `0`. No message bytes are ever written to disk; the path is only a rendezvous point ("doorbell") for `bind` and `connect`.

```
$ printf 'hello\n' | nc -U -w 1 /tmp/unixecho/echo.sock
hello
```

## Stale sockets and why Ctrl-C skips defer

Start without `os.Remove`, run the server, stop it with `Ctrl-C`, and start it again:

```
$ ls -l /tmp/unixecho/echo.sock
srw-------@ 1 tianbo  wheel  0 Dec 22 20:53 /tmp/unixecho/echo.sock

$ go run ./network/unixecho/server
2026/12/22 20:53:40 listen unix /tmp/unixecho/echo.sock: bind: address already in use
exit status 1
```

Here is what happens when you press `Ctrl-C`:

1. The terminal driver turns `Ctrl-C` (`0x03`) into a `SIGINT` signal sent to the foreground process group.
2. Without an `os/signal` handler, the kernel applies `SIGINT`'s default action: terminate the process immediately.
3. `defer ln.Close()` is a Go user-space mechanism that only runs on a normal return or a `panic` unwind, so it never runs.
4. On process exit, the kernel closes all open file descriptors—tearing down the listening socket—but never unlinks pathname socket files. Calling `unlink()` is something Go's `UnixListener.Close()` does in user space.

Trying to connect to that leftover file fails because the doorbell is still on disk while nobody is listening behind it:

```
Go net.Dial("unix", ...):  dial unix /tmp/unixecho/echo.sock: connect: connection refused
macOS nc -U:               exits with status 1 (silently, even with -v)
```

Even if the server caught `SIGINT` with `signal.NotifyContext`, `SIGKILL` (`kill -9`) can never be caught, so the server still unlinks any stale socket on startup:

```go
// unlink a stale socket left behind
if err := os.Remove(sockPath); err != nil && !errors.Is(err, os.ErrNotExist) {
	log.Fatal(err)
}
```

Ignoring `os.ErrNotExist` lets a clean first start succeed while still failing on real errors such as permission denied. One trade-off to keep in mind: blind `os.Remove` will steal the path from an already-running second copy of the server (existing connections on server #1 keep running, while new clients reach server #2). Production daemons avoid this by probing the socket or holding a separate lock file.

## Permissions, octal modes, and umask

```go
// 0o700 = rwx------ (owner only)
// x lets only you traverse into sockDir
if err := os.MkdirAll(sockDir, 0o700); err != nil {
	log.Fatal(err)
}
...
// 0o600 = rw------- (owner read/write)
// connect() requires the w bit
if err := os.Chmod(sockPath, 0o600); err != nil {
	log.Fatal(err)
}
```

Each octal digit sets permissions for **owner**, **group**, and **others**, summing `4` (`r`), `2` (`w`), and `1` (`x`):

- `0o755` (`rwxr-xr-x`): owner has full access; group and others can read and execute.
- `0o700` (`rwx------`): owner only. On a directory, `x` means **traverse (search)**—permission to resolve paths inside it. Without `x` on `/tmp/unixecho`, even the owner could not reach `/tmp/unixecho/echo.sock`.
- `0o600` (`rw-------`): owner read and write only; no `x` because a socket is never executed. Plain `0o600` is enough because `chmod(2)` ignores file-type bits such as `os.ModeSocket`.
- `0o400` (`r--------`): owner read-only, no `w` bit.

On Linux and macOS, `connect()` checks the **write** bit on the socket file (as well as `x` on every parent directory). Stripping `w` locks out even the owner:

```sh
chmod 0400 /tmp/unixecho/echo.sock
printf 'hello\n' | nc -U -w 1 /tmp/unixecho/echo.sock    # exits 1 (connect: permission denied)

chmod 0600 /tmp/unixecho/echo.sock
printf 'back online\n' | nc -U -w 1 /tmp/unixecho/echo.sock
# back online
```

Go's `net.Dial("unix", ...)` reports the underlying OS error directly:

```
dial unix /tmp/unixecho/echo.sock: connect: permission denied
```

Locking down the parent directory (`0o700`) solves two problems at once: it closes the brief race window between `net.Listen` creating the socket and `os.Chmod` tightening it, and it works on every Unix (POSIX mandates checking parent directory permissions, not permissions on the socket inode itself). To share a socket with a group (such as Docker's `docker` group), use `0o750` on the directory and `0o660` on the socket.

### Why `net.Listen` defaults to `0755` (`umask 0022`)

Without `os.Chmod`, `net.Listen("unix", ...)` creates the socket with mode `0755` (`srwxr-xr-x`). That comes from the shell's `umask` (`0022` by default on macOS)—a per-process bitmask of permission bits the kernel erases whenever a program creates a file, directory, or socket (`requested &^ umask`):

```
new socket/dir asks for   0777:  rwx rwx rwx
umask erases              0022:  --- -w- -w-   (owner 0, group 2=w, others 2=w)
--------------------------------------------
result                    0755:  rwx r-x r-x

new regular file asks for 0666:  rw- rw- rw-
umask erases              0022:  --- -w- -w-
--------------------------------------------
result                    0644:  rw- r-- r--

our MkdirAll asks for     0700:  rwx --- ---
umask erases              0022:  --- -w- -w-
--------------------------------------------
result                    0700:  rwx --- ---   (already off, unchanged)
```

Splitting permissions into a requested mode plus `umask` separates two decisions because `umask` can only take bits away, never add them:

- **The program sets the ceiling** for what kind of object it is creating (`0666` for data files, `0777` for directories and binaries, `0600`/`0700` for private resources).
- **The user or system sets the local policy** via `umask`—in a shell (`umask 077`), a login profile (`~/.zshrc`, `/etc/profile`), or a service unit (`UMask=` in systemd, `Umask` in launchd)—without changing the program's code.

## Not here yet

- **Clean shutdown on `SIGINT`/`SIGTERM`** (`signal.NotifyContext` closing `ln` so `defer ln.Close()` unlinks the socket on normal stop).
- **Datagram (`"unixgram"`) and sequenced-packet (`"unixpacket"`) sockets**, where message boundaries are preserved and `"unixgram"` clients must bind their own return socket path.
- **Peer credentials** (`LOCAL_PEERCRED`/`LOCAL_PEERPID` on macOS, `SO_PEERCRED` on Linux) to authenticate callers by kernel-verified UID, GID, and PID.
