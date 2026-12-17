package remoteinference

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A write that fails while the meter is idle must not count as the idle
// heartbeat: Publish retries on the next tick instead of waiting out the 10 s
// idle interval, so a snapshot directory that appears a moment after the
// connector starts gets its file promptly rather than after the app has
// already decided the connector is not running.
func TestPublishRetriesAFailedIdleWriteOnTheNextTick(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "later")
	path := filepath.Join(dir, "inference-throughput.json")
	m := NewMeter() // nothing counted: every snapshot is idle
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() { m.Publish(done, path, 10*time.Millisecond); close(stopped) }()
	defer func() {
		close(done)
		<-stopped
	}()
	time.Sleep(50 * time.Millisecond) // the first writes fail: dir does not exist yet
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("snapshot not written within 3 s of its directory appearing; a failed idle write was treated as the heartbeat")
}
