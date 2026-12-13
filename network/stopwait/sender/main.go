package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"time"
)

// data: [4-byte big-endian seq][0..1024 bytes payload] 0-byte payload =EOF
// ack: [4-byte big-endian seq]

const (
	headerSize = 4
	chunkSize  = 1024
	ackTimeout = 500 * time.Millisecond
	maxRetries = 5
)

func main() {
	conn, err := net.Dial("udp", "127.0.0.1:9001")
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()

	var seq uint32
	buf := make([]byte, headerSize+chunkSize)
	for {
		n, err := os.Stdin.Read(buf[headerSize:])
		if n > 0 { // can have n > 0 and err = io.EOF at the same time
			binary.BigEndian.PutUint32(buf[:headerSize], seq)
			if err := sendChunk(conn, buf[:headerSize+n]); err != nil {
				log.Fatal(err)
			}
			log.Printf("seq %d sent %d bytes", seq, n)
			seq++
		}
		if errors.Is(err, io.EOF) {
			binary.BigEndian.PutUint32(buf[:headerSize], seq)
			if err := sendChunk(conn, buf[:headerSize]); err != nil { // nil sends a 0-byte UDP datagram = EOF
				log.Fatal(err)
			}
			log.Printf("seq %d sent EOF, done", seq)
			return
		}
		if err != nil {
			log.Fatal(err)
		}
	}
}

func sendChunk(conn net.Conn, data []byte) error {
	ack := make([]byte, 16)
	seq := binary.BigEndian.Uint32(data[:headerSize])
	for attempt := 1; attempt <= maxRetries; attempt++ {
		if _, err := conn.Write(data); err != nil {
			return err
		}
		err := waitAck(conn, seq, ack) // stop and wait for ack before sending next chunk
		switch {
		case err == nil:
			return nil // received ack
		case errors.Is(err, os.ErrDeadlineExceeded):
			log.Printf("timeout on ACK (attempt %d/%d), retrying", attempt, maxRetries)
		default:
			return err
		}
	}
	return fmt.Errorf("no ACK after %d attempts", maxRetries)
}

func waitAck(conn net.Conn, expect uint32, ack []byte) error {
	if err := conn.SetReadDeadline(time.Now().Add(ackTimeout)); err != nil {
		return err
	}

	for {
		n, err := conn.Read(ack)
		if err != nil {
			return err
		}
		if n < headerSize {
			log.Printf("malformed ACK (%d bytes), ignoring", n)
			continue
		}
		seq := binary.BigEndian.Uint32(ack[:headerSize])
		if seq != expect {
			log.Printf("unexpected ACK seq %d (expect %d), ignoring", seq, expect)
			continue
		}
		return nil
	}
}
