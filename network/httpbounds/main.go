package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"
)

func main() {
	mux := http.NewServeMux()

	mux.HandleFunc("/slow-headers", func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		fmt.Fprintln(w, "finally")
	})

	mux.HandleFunc("/stream", func(w http.ResponseWriter, r *http.Request) {
		flusher := w.(http.Flusher)
		for i := range 5 {
			fmt.Fprintf(w, "chunk %d\n", i)
			flusher.Flush()
			time.Sleep(100 * time.Millisecond)
		}
	})

	// oversized response 10 KiB
	mux.HandleFunc("/huge", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, strings.Repeat("x", 10<<10))
	})

	// redirect 302
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/target", http.StatusFound)
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	// client := &http.Client{Timeout: 200 * time.Millisecond}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.ResponseHeaderTimeout = 200 * time.Millisecond
	client := &http.Client{
		Transport: tr,
		// stop at the first redirect instead of silently following up to 10 hops
		// ErrUseLastResponse returns 3xx response itself with err == nil
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	fmt.Println("--- /slow-headers ---")
	if resp, err := client.Get(srv.URL + "/slow-headers"); err != nil {
		fmt.Println("err:", err)
	} else {
		resp.Body.Close()
	}

	fmt.Println("--- /stream ---")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/stream", nil)
	if err != nil {
		fmt.Println("err:", err)
		return
	}

	resp, err := client.Do(req)
	if err != nil {
		fmt.Println("err:", err)
		return
	}
	defer resp.Body.Close()

	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		fmt.Println("got:", sc.Text())
	}
	fmt.Println("stream end:", sc.Err())

	fmt.Println("--- /huge ---")
	if resp, err := client.Get(srv.URL + "/huge"); err != nil {
		fmt.Println("err:", err)
	} else {
		// 4xx/5xx returns nil err
		if resp.StatusCode != http.StatusOK {
			fmt.Println("unexpected status:", resp.Status)
		}
		// read at most maxBytes+1 so we can tell "exactly 1024 bytes"
		// apart from "exceeded 1024 bytes"
		const maxBytes = 1024
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
		resp.Body.Close() // stopped before EOF, socket closes instead of draining all bytes to prevent OOM
		if err != nil {
			fmt.Println("read err:", err)
		} else if len(body) > maxBytes {
			fmt.Printf("truncated: exceeded %d byte limit\n", maxBytes)
		} else {
			fmt.Printf("read %d bytes\n", len(body))
		}
	}

	fmt.Println("--- /redirect ---")
	if resp, err := client.Get(srv.URL + "/redirect"); err != nil {
		fmt.Println("err:", err)
	} else {
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		fmt.Printf("status=%d location=%s\n", resp.StatusCode, resp.Header.Get("Location"))
	}
}
