package remoteinference

import (
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// Each offloaded request builds its own transport (the first-byte timeout is per tier), so a connection it
// leaves idle can never be reused. It must be closed when the answer ends: a kept-alive one stays open, with
// its two goroutines, until the tier hangs up, and a busy Mac gathers one per offloaded request.
func TestOverflowClosesTheTierConnectionAfterTheAnswer(t *testing.T) {
	var mu sync.Mutex
	states := map[net.Conn]http.ConnState{}
	g := httptest.NewUnstartedServer(ok("gpu"))
	g.Config.ConnState = func(c net.Conn, s http.ConnState) {
		mu.Lock()
		states[c] = s
		mu.Unlock()
	}
	g.Start()
	t.Cleanup(g.Close)

	o := &Overflow{GPU: &Tier{Name: "gpu", BaseURL: g.URL + "/v1", Model: "qwen3-32b"}}
	for i := 0; i < 3; i++ {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		if !o.try(w, r, o.GPU, nil) || w.Body.String() != "gpu" {
			t.Fatalf("request %d was not answered by the tier: %q", i, w.Body.String())
		}
	}

	open := func() (n, total int) {
		mu.Lock()
		defer mu.Unlock()
		for _, s := range states {
			if s != http.StateClosed {
				n++
			}
		}
		return n, len(states)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		n, total := open()
		if total == 3 && n == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d of %d tier connections are still open after their answers ended", n, total)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
