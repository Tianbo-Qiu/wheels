package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"
)

const (
	interval = time.Second
	timeout  = 2 * time.Second
)

func main() {
	count := flag.Int("c", 0, "stop after this many of pings (0 = until Ctrl+C)")
	flag.Parse()

	if flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: tcping [-c count] host:port")
		os.Exit(2)
	}

	addr, err := net.ResolveTCPAddr("tcp", flag.Arg(0))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	var times []time.Duration // successful connects only
	sent := 0
	for *count == 0 || sent < *count {
		select {
		case <-ctx.Done():
		case <-time.After(interval):
		}

		duration, err := ping(ctx, addr)
		if err != nil && ctx.Err() != nil {
			break
		}
		d := duration.Round(time.Microsecond)
		sent++
		switch {
		case err == nil:
			times = append(times, d)
			fmt.Printf("connected to %s: time=%v\n", addr, d)
		case errors.Is(err, syscall.ECONNREFUSED):
			// an RST comes back: the host is up, nothing listens on the port,
			// and the time is still a real round trip
			fmt.Printf("refused by %s: time=%v, (host up, port closed)\n", addr, d)
		default:
			// timeout, no route, etc: no reply at all
			fmt.Printf("no reply from %s: %v\n", addr, err)
		}
	}

	if len(times) > 0 {
		var sum time.Duration
		for _, d := range times {
			sum += d
		}
		avg := (sum / time.Duration(len(times))).Round(time.Microsecond)
		fmt.Printf("min/avg/max = %v/%v/%v\n", slices.Min(times), avg, slices.Max(times))
	}
}

// ping times a TCP handshake. Dial returns once SYN-ACK arrives,
// so the time is about one round trip.
func ping(ctx context.Context, addr *net.TCPAddr) (time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var dialer net.Dialer
	start := time.Now()
	conn, err := dialer.DialContext(ctx, "tcp", addr.String())
	elapsed := time.Since(start)
	if err != nil {
		return elapsed, err
	}
	conn.Close()
	return elapsed, nil
}
