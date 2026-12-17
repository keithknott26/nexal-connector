package presence

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"nexal/connector/internal/sysinfo"
)

func TestHostInfoSentAfterSnapshotAndPeersRecorded(t *testing.T) {
	conn := newFake(nil,
		`{"v":1,"type":"snapshot","online":["self","peer1"],"infos":{"peer1":{"os":"macOS 27.0","chip":"Apple M4","tunnelAddress":"100.86.1.2"}},"at":"x"}`,
		`{"v":1,"type":"host.info","hostId":"peer2","info":{"os":"macOS 26.1","batteryPercent":80,"batteryState":"charging"},"at":"x"}`,
		`{"v":1,"type":"host.info","hostId":"self","info":{"os":"spoofed"},"at":"x"}`)
	sent := make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c, err := New(Options{
		HostID: "self",
		Dial:   func(context.Context) (Conn, error) { return conn, nil },
		Info: func(context.Context) sysinfo.Info {
			select {
			case sent <- struct{}{}:
			default:
			}
			return sysinfo.Info{OS: "macOS 27.0", Cores: 10}
		},
		InfoEvery: time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = c.Run(ctx) }()
	select {
	case <-sent:
	case <-time.After(2 * time.Second):
		t.Fatal("host.info was never collected")
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		conn.mu.Lock()
		written := append([]string(nil), conn.written...)
		conn.mu.Unlock()
		infos := c.Snapshot().Infos
		var frame map[string]any
		for _, w := range written {
			if strings.Contains(w, `"host.info"`) {
				_ = json.Unmarshal([]byte(w), &frame)
			}
		}
		if frame != nil && len(infos) == 2 {
			if infos["peer1"].TunnelAddress != "100.86.1.2" || infos["peer2"].BatteryPercent != 80 {
				t.Fatalf("infos = %+v", infos)
			}
			if _, spoofed := infos["self"]; spoofed {
				t.Fatal("own id must not be recorded as a peer")
			}
			if frame["info"].(map[string]any)["os"] != "macOS 27.0" {
				t.Fatalf("frame = %v", frame)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("written=%v infos=%v", written, infos)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestInfoReportingCadence(t *testing.T) {
	a := sysinfo.Info{ReportedAt: "before", CanaryLastCheckedAt: "before"}
	b := sysinfo.Info{ReportedAt: "after", CanaryLastCheckedAt: "after"}
	if !shouldReportInfo(a, b, false, 0) {
		t.Fatal("initial report suppressed")
	}
	for _, elapsed := range []time.Duration{time.Minute, 4 * time.Minute, 5*time.Minute - time.Nanosecond} {
		if shouldReportInfo(a, b, true, elapsed) {
			t.Fatalf("unchanged telemetry sent at %v", elapsed)
		}
	}
	if !shouldReportInfo(a, b, true, 5*time.Minute) {
		t.Fatal("freshness refresh suppressed")
	}
	b.CanaryStatus = "alert"
	if !shouldReportInfo(a, b, true, time.Minute) {
		t.Fatal("security status change suppressed")
	}
}

// At the info bound a snapshot must still refresh a host it already holds
// (as host.info does) while refusing a new one.
func TestSnapshotRefreshesKnownInfoAtCap(t *testing.T) {
	c, err := New(Options{HostID: "self", Dial: func(context.Context) (Conn, error) { return nil, nil }})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < maxOnline-1; i++ {
		c.infos[fmt.Sprintf("filler%d", i)] = sysinfo.Info{}
	}
	c.infos["peer1"] = sysinfo.Info{OS: "old"}
	if !c.handle([]byte(`{"v":1,"type":"snapshot","online":["peer1"],"infos":{"peer1":{"os":"new"},"peer2":{"os":"x"}}}`)) {
		t.Fatal("snapshot not applied")
	}
	infos := c.Snapshot().Infos
	if infos["peer1"].OS != "new" {
		t.Fatalf("known host not refreshed at cap: %q", infos["peer1"].OS)
	}
	if _, added := infos["peer2"]; added || len(infos) != maxOnline {
		t.Fatalf("new host admitted past the cap: len=%d", len(infos))
	}
}

// The five-minute freshness resend of unchanged details must follow the
// injected Clock: with Sleep advancing that clock one InfoEvery per check, a
// report goes out at t=0 and again at t=InfoRefreshInterval, and not between.
func TestUnchangedHostInfoRefreshesOnTheInjectedClock(t *testing.T) {
	conn := newFake(nil, `{"v":1,"type":"snapshot","online":["self"],"at":"x"}`)
	const every = time.Minute
	checks := int(InfoRefreshInterval/every) + 1 // t=0 .. t=InfoRefreshInterval
	var mu sync.Mutex
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	infoSleeps := 0
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c, err := New(Options{
		HostID:    "self",
		Dial:      func(context.Context) (Conn, error) { return conn, nil },
		Info:      func(context.Context) sysinfo.Info { return sysinfo.Info{OS: "macOS 27.0", Cores: 10} },
		InfoEvery: every,
		Clock: func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return now
		},
		Sleep: func(ctx context.Context, d time.Duration) error {
			if d != every {
				<-ctx.Done()
				return ctx.Err()
			}
			mu.Lock()
			defer mu.Unlock()
			infoSleeps++
			if infoSleeps == checks {
				close(done)
				return context.Canceled
			}
			now = now.Add(d)
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = c.Run(ctx) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("info loop never reached the refresh interval")
	}
	conn.mu.Lock()
	defer conn.mu.Unlock()
	frames := 0
	for _, w := range conn.written {
		if strings.Contains(w, `"host.info"`) {
			frames++
		}
	}
	if frames != 2 {
		t.Fatalf("host.info frames = %d over %d checks, want 2 (initial + one freshness refresh)", frames, checks)
	}
}
