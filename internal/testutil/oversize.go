package testutil

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"
)

// PostOversizedBody sends the headers of a JSON POST that announces bodyLen
// bytes and returns the server's answer without ever sending the body.
//
// A server that enforces a body limit answers (413) as soon as it has read the
// headers and closes the connection. A normal client that is still writing the
// body then fails with "broken pipe" or "connection reset" before it can read
// the response, which makes such tests flaky. Reading the response first
// avoids that race. The caller closes resp.Body.
func PostOversizedBody(tb testing.TB, addr, path string, bodyLen int) *http.Response {
	tb.Helper()
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		tb.Fatalf("dial %s: %v", addr, err)
	}
	tb.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	req := fmt.Sprintf("POST %s HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n",
		path, addr, bodyLen)
	if _, err := conn.Write([]byte(req)); err != nil {
		tb.Fatalf("write request head: %v", err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		tb.Fatalf("read response: %v", err)
	}
	tb.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}
