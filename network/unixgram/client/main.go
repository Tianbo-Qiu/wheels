package main

import (
	"fmt"
	"log"
	"net"
	"os"
)

const (
	sockDir    = "/tmp/unixgram"
	serverSock = sockDir + "/server.sock"
)

func main() {
	// unix sockets have no ephemeral ports
	// so the client binds its own path for
	// the server to reply to. PID avoids
	// collisions between clients
	clientSock := fmt.Sprintf("%s/client-%d.sock", sockDir, os.Getpid())
	pc, err := net.ListenPacket("unixgram", clientSock)
	if err != nil {
		log.Fatal(err)
	}
	defer os.Remove(clientSock)
	defer pc.Close()

	serverAddr := &net.UnixAddr{Name: serverSock, Net: "unixgram"}

	for i := 0; i < 3; i++ {
		if _, err := pc.WriteTo([]byte("ping"), serverAddr); err != nil {
			log.Fatal(err)
		}
	}

	buf := make([]byte, 1024)
	for i := 0; i < 3; i++ {
		n, addr, err := pc.ReadFrom(buf)
		if err != nil {
			log.Fatal(err)
		}
		log.Printf("reply %d: %q from %v", i+1, buf[:n], addr)
	}
}
