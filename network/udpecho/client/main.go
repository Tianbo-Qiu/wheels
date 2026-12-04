package main

import (
	"bufio"
	"log"
	"net"
	"os"
	"time"
)

func main() {
	conn, err := net.Dial("udp", "127.0.0.1:9001")
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()
	log.Printf("%s → %s", conn.LocalAddr(), conn.RemoteAddr())

	scanner := bufio.NewScanner(os.Stdin)
	buffer := make([]byte, 1024)

	for scanner.Scan() {
		if _, err := conn.Write([]byte(scanner.Text())); err != nil {
			log.Print(err)
			continue
		}

		// UDP never promises a reply
		// without a deadline, a lost datagram blocks forever
		conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, err := conn.Read(buffer)
		if err != nil {
			// "read: connection refused": ICMP port unreachable
			// "i/o timeout": lost, no server, or slow. can't tell
			log.Print(err)
			continue
		}
		log.Printf("received: %q", buffer[:n])
	}

	if err := scanner.Err(); err != nil {
		log.Fatal(err)
	}
}
