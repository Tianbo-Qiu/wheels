package main

import (
	"encoding/binary"
	"errors"
	"flag"
	"log"
	"net"
	"os"
	"time"
)

const (
	headerSize = 4
	chunkSize  = 1024 // under Ethernet's 1472-byte UDP payload limit
	linger     = 2 * time.Second
)

func main() {
	dropData := flag.Int("drop-data", 0, "drop the Nth received datagram (0 = none)")
	dropAck := flag.Int("drop-ack", 0, "drop the ACK for the Nth received datagram (0 = none)")
	delayAck := flag.Int("delay-ack", 0, "delay the ACK for the Nth received datagram by 700ms (0 = none)")
	flag.Parse()

	pc, err := net.ListenPacket("udp", "127.0.0.1:9001")
	if err != nil {
		log.Fatal(err)
	}
	defer pc.Close()
	log.Printf("listening on %s", pc.LocalAddr())

	buf := make([]byte, headerSize+chunkSize)
	ack := make([]byte, headerSize)
	var expect uint32
	seen := 0
	eof := false
	for {
		if eof { // exit only after 2s of silence (sender must have received our ACK)
			if err := pc.SetReadDeadline(time.Now().Add(linger)); err != nil {
				log.Fatal(err)
			}
		}
		n, addr, err := pc.ReadFrom(buf)
		if eof && errors.Is(err, os.ErrDeadlineExceeded) {
			log.Print("done")
			return
		}
		if err != nil {
			log.Fatal(err)
		}
		seen++
		if seen == *dropData {
			log.Printf("DROP data #%d (%d bytes)", seen, n)
			continue
		}

		if n < headerSize {
			log.Printf("#%d malformed packet (%d bytes), ignoring", seen, n)
			continue
		}

		seq := binary.BigEndian.Uint32(buf[:headerSize])
		payload := buf[headerSize:n]

		switch {
		case seq == expect: // new chunk in order: write it and advance expect
			if len(payload) > 0 {
				if _, err := os.Stdout.Write(payload); err != nil {
					log.Fatal(err)
				}
				log.Printf("#%d seq=%d received %d bytes", seen, seq, len(payload))
			}
			expect++
		case seq < expect: // duplicate (earlier ACK was lost): skip write, still re-ACK below
			log.Printf("#%d seq=%d duplicate (expect=%d), re-ACKing", seen, seq, expect)
		default: // seq > expect: out of order, ignore
			log.Printf("#%d seq=%d unexpected (expect=%d), ignoring", seen, seq, expect)
			continue
		}

		switch {
		case seen == *dropAck:
			log.Printf("#%d seq=%d DROP ACK", seen, seq)
		case seen == *delayAck:
			log.Printf("#%d seq=%d DELAY ACK 700ms", seen, seq)
			delayedAck := make([]byte, headerSize)
			binary.BigEndian.PutUint32(delayedAck, seq)
			go func() {
				time.Sleep(700 * time.Millisecond)
				log.Printf("sending delayed ACK seq=%d", seq)
				pc.WriteTo(delayedAck, addr)
			}()
		default:
			binary.BigEndian.PutUint32(ack, seq)
			if _, err := pc.WriteTo(ack, addr); err != nil {
				log.Fatal(err)
			}
		}

		if len(payload) == 0 && !eof { // 0-byte payload = EOF (UDP has no FIN)
			eof = true
			log.Printf("EOF received, lingering %s", linger)
		}
	}
}
