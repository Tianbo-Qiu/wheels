package main

import (
	"log"
	"net"
)

const serverSock = "/tmp/unixpacket/server.sock"

func main() {
	// unlike "unixgram", no client socket path is needed
	conn, err := net.Dial("unixpacket", serverSock)
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()

	msgs := []string{"ping", "ping", "hello world", "done"}
	for _, m := range msgs {
		if _, err := conn.Write([]byte(m)); err != nil {
			log.Fatal(err)
		}
	}

	buf := make([]byte, 1024)
	for i := range msgs {
		n, err := conn.Read(buf)
		if err != nil {
			log.Fatal(err)
		}
		log.Printf("reply %d: %q", i+1, buf[:n])
	}
}
