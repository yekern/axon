// Command verifyhelper provides small dependency-free helpers for
// scripts/verify-release.sh: an ephemeral free TCP port, an embedded
// Redis-compatible miniredis server, and a bounded HTTP readiness poller.
package main

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/alicebob/miniredis/v2"
)

func main() {
	if len(os.Args) < 2 {
		fail("usage: verifyhelper <freeport|miniredis|wait-http URL EXPECTED [TIMEOUT_SECONDS]>")
	}
	switch os.Args[1] {
	case "freeport":
		freePort()
	case "miniredis":
		serveMiniRedis()
	case "wait-http":
		if len(os.Args) < 4 {
			fail("usage: verifyhelper wait-http URL EXPECTED [TIMEOUT_SECONDS]")
		}
		timeout := 15 * time.Second
		if len(os.Args) >= 5 {
			n, err := strconv.Atoi(os.Args[4])
			if err != nil || n <= 0 {
				fail("invalid timeout seconds %q", os.Args[4])
			}
			timeout = time.Duration(n) * time.Second
		}
		waitHTTP(os.Args[2], os.Args[3], timeout)
	default:
		fail("unknown helper %q", os.Args[1])
	}
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}

func freePort() {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fail("freeport: %v", err)
	}
	addr := ln.Addr().(*net.TCPAddr)
	_ = ln.Close()
	fmt.Println(addr.Port)
}

func serveMiniRedis() {
	mr, err := miniredis.Run()
	if err != nil {
		fail("miniredis: %v", err)
	}
	defer mr.Close()
	fmt.Println(mr.Addr())
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig
}

func waitHTTP(rawURL, expected string, timeout time.Duration) {
	client := &http.Client{Timeout: 500 * time.Millisecond}
	deadline := time.Now().Add(timeout)
	var lastErr error
	for time.Now().Before(deadline) {
		resp, err := client.Get(rawURL)
		if err == nil {
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			_ = resp.Body.Close()
			if readErr == nil && resp.StatusCode == http.StatusOK && (expected == "" || strings.Contains(string(body), expected)) {
				return
			}
			lastErr = fmt.Errorf("status=%d body=%q read=%v", resp.StatusCode, string(body), readErr)
		} else {
			lastErr = err
		}
		time.Sleep(50 * time.Millisecond)
	}
	fail("wait-http %s not ready within %s: %v", rawURL, timeout, lastErr)
}
