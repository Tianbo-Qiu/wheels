package main

import (
	"io"
	"log"
	"net"
)

func main() {
	ln, err := net.Listen("tcp", "127.0.0.1:9001")
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("listening on %s", ln.Addr())

	for {
		conn, err := ln.Accept()
		if err != nil {
			log.Print(err)
			continue
		}
		go handle(conn)
	}
}

func handle(conn net.Conn) {
	defer conn.Close()
	addr := conn.RemoteAddr()

	in := tap{addr, "in"}
	out := tap{addr, "out"}

	r := io.TeeReader(conn, in)
	w := io.MultiWriter(conn, out)
	n, err := io.Copy(w, r)
	log.Printf("%s: echoed %d bytes, err=%v", addr, n, err)
}

// tap is an io.Writer that logs what it's given
type tap struct {
	addr net.Addr
	tag  string
}

func (t tap) Write(p []byte) (int, error) {
	log.Printf("%s [%s]: got %d bytes, %q", t.addr, t.tag, len(p), p)
	return len(p), nil // nil error: a tap must not break the traffic
}
