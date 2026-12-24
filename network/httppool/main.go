package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"sync"
	"time"
)

func runRound(client *http.Client, url string, n int) {
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()

			trace := &httptrace.ClientTrace{
				// fires right when transport hands this request a TCP socket
				GotConn: func(info httptrace.GotConnInfo) {
					fmt.Printf("req %d: reused=%-5v local=%s\n", i, info.Reused, info.Conn.LocalAddr())
				},
				// fires when transport tries to return the socket to the idle pool
				PutIdleConn: func(err error) {
					if err != nil {
						fmt.Printf("req %d: dropped from pool: %v\n", i, err)
					}
				},
			}
			ctx := httptrace.WithClientTrace(context.Background(), trace)
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
			if err != nil {
				log.Fatal(err)
			}

			resp, err := client.Do(req)
			if err != nil {
				log.Fatal(err)
			}

			// drain to EOF so transport knows the wire is clean and returns the socket to the poll
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}()
	}
	wg.Wait()
}

func main() {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(50 * time.Millisecond)
		fmt.Fprintln(w, "hello")
	}))
	defer srv.Close()

	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConnsPerHost = 10 // widen the per-host idle shelf from 2 to 10
	client := &http.Client{Transport: tr}

	fmt.Println("--- round 1 ---")
	runRound(client, srv.URL, 5)

	time.Sleep(10 * time.Millisecond)
	fmt.Println("--- round 2 ---")
	runRound(client, srv.URL, 5)
}
