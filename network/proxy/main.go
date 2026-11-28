package main

import (
	"io"
	"log"
	"net"
	"sync"
)

const (
	listenAddr   = "127.0.0.1:9001"
	upstreamAddr = "127.0.0.1:9000"
)

func main() {
	ln, err := net.Listen("tcp", listenAddr)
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

		go proxy(conn)
	}
}

func proxy(client net.Conn) {
	defer client.Close()

	log.Printf("%s connected", client.RemoteAddr())

	upstream, err := net.Dial("tcp", upstreamAddr)
	if err != nil {
		log.Print(err)
		return
	}
	defer upstream.Close()
	log.Printf("proxying between %s and %s", client.RemoteAddr(), upstream.RemoteAddr())

	var wg sync.WaitGroup
	wg.Go(func() { pipe(upstream, client) })
	wg.Go(func() { pipe(client, upstream) })
	wg.Wait()
	log.Printf("%s done", client.RemoteAddr())
}

func pipe(dst, src net.Conn) {
	n, err := io.Copy(dst, src)
	log.Printf("%s -> %s: copied %d bytes, err=%v", src.RemoteAddr(), dst.RemoteAddr(), n, err)
	// forward FIN
	dst.(*net.TCPConn).CloseWrite()
}
