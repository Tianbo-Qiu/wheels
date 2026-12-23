package main

import (
	"errors"
	"io"
	"log"
	"net"
	"os"
)

const (
	sockDir  = "/tmp/unixecho"
	sockPath = sockDir + "/echo.sock"
)

func main() {
	// 0o700 = rwx------ (owner only)
	// x lets only you traverse into sockDir
	if err := os.MkdirAll(sockDir, 0o700); err != nil {
		log.Fatal(err)
	}

	// unlink a stale socket left behind
	if err := os.Remove(sockPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Fatal(err)
	}

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		log.Fatal(err)
	}
	defer ln.Close()

	// 0o600 = rw------- (owner read/write)
	// connect() requires the w bit
	if err := os.Chmod(sockPath, 0o600); err != nil {
		log.Fatal(err)
	}

	log.Printf("listening on %s", sockPath)

	for {
		conn, err := ln.Accept()
		if err != nil {
			log.Print(err)
			continue
		}
		go func(c net.Conn) {
			defer c.Close()
			_, _ = io.Copy(c, c)
		}(conn)
	}
}
