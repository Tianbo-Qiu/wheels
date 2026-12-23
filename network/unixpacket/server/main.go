package main

import (
	"errors"
	"io"
	"log"
	"net"
	"os"
)

const (
	sockDir  = "/tmp/unixpacket"
	sockPath = sockDir + "/server.sock"
)

func main() {
	if err := os.MkdirAll(sockDir, 0o700); err != nil {
		log.Fatal(err)
	}
	if err := os.Remove(sockPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Fatal(err)
	}

	// "unixpacket" is SOCK_SEQPACKET: Listen/Accept like "unix",
	// while keeping message boundaries like "unixgram"
	ln, err := net.Listen("unixpacket", sockPath)
	if err != nil {
		log.Fatal(err)
	}
	defer ln.Close()

	log.Printf("listening on %s", sockPath)

	for {
		conn, err := ln.Accept()
		if err != nil {
			log.Print(err)
			continue
		}
		go handle(conn)
	}
}

func handle(c net.Conn) {
	defer c.Close()

	buf := make([]byte, 1024)
	for {
		n, err := c.Read(buf)
		if err != nil {
			// unlike "unixgram", client close delivers io.EOF
			if errors.Is(err, io.EOF) {
				log.Print("client closed")
			} else {
				log.Print(err)
			}
			return
		}
		log.Printf("received: %q", buf[:n])
		if _, err := c.Write(buf[:n]); err != nil {
			log.Print(err)
			return
		}
	}
}
