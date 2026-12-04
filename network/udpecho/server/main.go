package main

import (
	"log"
	"net"
)

func main() {
	pc, err := net.ListenPacket("udp", "127.0.0.1:9001")
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("listening on %s", pc.LocalAddr())

	buffer := make([]byte, 1024)
	for {
		n, addr, err := pc.ReadFrom(buffer)
		if err != nil {
			log.Print(err)
			continue
		}
		log.Printf("received %d bytes from %s: %q", n, addr, buffer[:n])

		n, err = pc.WriteTo(buffer[:n], addr)
		if err != nil {
			log.Print(err)
			continue
		}
		log.Printf("wrote %d bytes to %s", n, addr)
	}
}
