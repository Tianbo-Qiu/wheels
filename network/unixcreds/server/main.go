//go:build linux

package main

import (
	"errors"
	"fmt"
	"log"
	"net"
	"os"

	"golang.org/x/sys/unix"
)

const (
	sockDir  = "/tmp/unixcreds"
	sockPath = sockDir + "/server.sock"
)

func main() {
	// allow all local users to connect so the service can authorize clients
	// based on credentials obtained via SO_PEERCRED
	if err := os.MkdirAll(sockDir, 0o755); err != nil {
		log.Fatal(err)
	}
	if err := os.Remove(sockPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Fatal(err)
	}

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		log.Fatal(err)
	}
	defer ln.Close()

	if err := os.Chmod(sockPath, 0o666); err != nil {
		log.Fatal(err)
	}

	log.Printf("listening on %s (server uid=%d)", sockPath, os.Getuid())

	for {
		conn, err := ln.Accept()
		if err != nil {
			log.Print(err)
			continue
		}
		go handle(conn.(*net.UnixConn))
	}
}

func handle(c *net.UnixConn) {
	defer c.Close()

	cred, err := peerCred(c)
	if err != nil {
		log.Print(err)
		return
	}

	if cred.Uid != uint32(os.Getuid()) {
		log.Printf("denied: pid=%d uid=%d gid=%d", cred.Pid, cred.Uid, cred.Gid)
		_, _ = c.Write([]byte("access denied\n"))
		return
	}

	msg := fmt.Sprintf("welcome pid=%d uid=%d gid=%d\n", cred.Pid, cred.Uid, cred.Gid)
	log.Print("allowed: ", msg)
	_, _ = c.Write([]byte(msg))
}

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
