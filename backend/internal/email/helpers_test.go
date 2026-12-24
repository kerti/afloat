package email

import (
	"fmt"
	"net"
	"strconv"
	"sync"
	"testing"
)

// formatAll is every way a logger or a test might print err.
func formatAll(err error) string {
	return fmt.Sprintf("%v|%+v|%#v|%s|%q", err, err, err, err, err)
}

type listenAddr struct {
	host string
	port int
}

// hungListener accepts connections and never speaks: a relay that took the TCP
// handshake and hung.
func hungListener(t *testing.T) listenAddr {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	var mu sync.Mutex
	var conns []net.Conn
	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			_ = c.Close()
		}
	})
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, conn)
			mu.Unlock()
		}
	}()
	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	return listenAddr{host, port}
}
