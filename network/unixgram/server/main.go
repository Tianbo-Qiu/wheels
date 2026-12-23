package main

import (
	"errors"
	"log"
	"net"
	"os"
)

const (
	sockDir  = "/tmp/unixgram"
	sockPath = sockDir + "/server.sock"
)

func main() {
	if err := os.MkdirAll(sockDir, 0o700); err != nil {
		log.Fatal(err)
	}
	if err := os.Remove(sockPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Fatal(err)
	}

	pc, err := net.ListenPacket("unixgram", sockPath)
	if err != nil {
		log.Fatal(err)
	}
	// close runs first, then remove
	// UnixConn.Close never unlinks the socket file
	defer os.Remove(sockPath)
	defer pc.Close()

	log.Printf("listening on %s", sockPath)

	buf := make([]byte, 1024)
	for {
		n, addr, err := pc.ReadFrom(buf)
		if err != nil {
			log.Print(err)
			continue
		}
		log.Printf("received %q from %v", buf[:n], addr)

		// echo back to the sender's address
		if _, err := pc.WriteTo(buf[:n], addr); err != nil {
			log.Printf("reply to %v failed: %v", addr, err)
		}
	}
}
