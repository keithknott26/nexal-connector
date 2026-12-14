package cybersecurity

import (
	"bytes"
	"io"
	"net"
	"testing"
	"time"
)

// handleHoneypotConn must send the banner, read at most honeypotReadLimit
// bytes and then close the connection rather than holding it open.
func TestHandleHoneypotConnSendsBannerAndStopsAtReadLimit(t *testing.T) {
	server, client := net.Pipe()
	defer client.Close()
	done := make(chan struct{})
	go func() {
		handleHoneypotConn(server, HoneypotService{Name: "ssh", Port: 22, Banner: []byte("SSH-2.0-decoy\r\n")})
		close(done)
	}()

	_ = client.SetDeadline(time.Now().Add(3 * time.Second))
	banner := make([]byte, len("SSH-2.0-decoy\r\n"))
	if _, err := io.ReadFull(client, banner); err != nil || string(banner) != "SSH-2.0-decoy\r\n" {
		t.Fatalf("banner = %q, %v", banner, err)
	}
	// net.Pipe is unbuffered: each write completes only when the handler reads
	// it, so writing past the limit proves the handler stopped reading.
	n, err := client.Write(bytes.Repeat([]byte("x"), honeypotReadLimit+64))
	if err == nil || n != honeypotReadLimit {
		t.Fatalf("handler consumed %d bytes (err %v), want exactly %d then close", n, err, honeypotReadLimit)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("handler did not return after the read limit")
	}
}

// A client that is already gone when the banner is written must not leave the
// handler blocked; it returns and closes its side.
func TestHandleHoneypotConnReturnsWhenBannerWriteFails(t *testing.T) {
	server, client := net.Pipe()
	client.Close()
	done := make(chan struct{})
	go func() {
		handleHoneypotConn(server, HoneypotService{Name: "http", Port: 80, Banner: []byte("HTTP/1.0 200 OK\r\n")})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("handler blocked on a closed client")
	}
	if _, err := server.Write([]byte("x")); err == nil {
		t.Fatal("handler left its side of the connection open")
	}
}

// With no banner the handler only reads, and returns when the client hangs up.
func TestHandleHoneypotConnWithoutBannerReturnsOnClientClose(t *testing.T) {
	server, client := net.Pipe()
	done := make(chan struct{})
	go func() { handleHoneypotConn(server, HoneypotService{Name: "smb", Port: 445}); close(done) }()
	_ = client.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := client.Write([]byte("hello")); err != nil {
		t.Fatalf("write: %v", err)
	}
	client.Close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("handler did not return after the client closed")
	}
}
