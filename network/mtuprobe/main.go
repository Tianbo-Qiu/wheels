//go:build darwin

package main

import (
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

const (
	headerLength = 20 + 8               // IPv4 header + UDP header
	maxPayload   = 65535 - headerLength // the biggest UDP payload IPv4 allows
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: mtuprobe host:port")
		os.Exit(2)
	}

	// DF is an IPv4 heder bit, IPv6 routers never fragment
	dialer := net.Dialer{Control: dontFragment}
	conn, err := dialer.Dial("udp4", os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()

	buf := make([]byte, maxPayload)
	lo, hi := 0, maxPayload+1
	for lo < hi {
		mid := lo + (hi-lo)/2 // round down
		ok, err := fits(conn, buf[:mid])
		if err != nil {
			log.Fatal(err)
		}
		msg := "fits"
		if ok {
			lo = mid + 1 // mid fits, the first unknown (too-big) size now above it
		} else {
			hi = mid
			msg = "too big"
		}
		fmt.Printf("probe %5d bytes: %s\n", mid, msg)
	}
	largest := lo - 1
	fmt.Printf("largest payload size %d bytes, packet size %d bytes\n", largest, largest+headerLength)

	if limit, err := unix.SysctlUint32("net.inet.udp.maxdgram"); err == nil && largest == int(limit) {
		fmt.Printf("not the MTU: macOS send limit net.inet.udp.maxdgram %d bytes\n", limit)
	}
}

// dontFragment sets the DF bit on every packet this socket sends
func dontFragment(network, address string, c syscall.RawConn) error {
	var opErr error
	err := c.Control(func(fd uintptr) {
		opErr = unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_DONTFRAG, 1)
	})
	if err != nil {
		return err
	}
	return opErr
}

// fits sends one datagram and reports whether the kernel let it out whole
func fits(conn net.Conn, payload []byte) (bool, error) {
	_, err := conn.Write(payload)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, unix.EMSGSIZE):
		return false, nil // "message too long": refused instead of fragmented
	default:
		return false, err
	}
}
