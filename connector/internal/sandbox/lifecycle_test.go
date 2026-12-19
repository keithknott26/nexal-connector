package sandbox

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeHyp struct {
	mu     sync.Mutex
	alive  map[string]bool
	killed []string
	starts int
}

func (f *fakeHyp) Start(ctx context.Context, s Spec) (Handle, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts++
	if f.alive == nil {
		f.alive = map[string]bool{}
	}
	f.alive["l-"+s.SandboxID] = true
	return Handle{SandboxID: s.SandboxID, Label: "l-" + s.SandboxID, Guest: "/nonexistent"}, nil
}
func (f *fakeHyp) Stop(ctx context.Context, h Handle) error { return nil }
func (f *fakeHyp) Kill(ctx context.Context, h Handle) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.killed = append(f.killed, h.Label)
	delete(f.alive, h.Label)
	return nil
}
func (f *fakeHyp) Alive(ctx context.Context, h Handle) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.alive[h.Label], nil
}

type fakeDev struct {
	mu      sync.Mutex
	alive   bool
	deleted []string
	ups     []DevUpSpec
}

func (f *fakeDev) Up(ctx context.Context, s DevUpSpec) (DevUpResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ups = append(f.ups, s)
	return DevUpResult{MeshIP: "100.64.0.5"}, nil
}
func (f *fakeDev) Alive(ctx context.Context, ws string) (bool, error) { return f.alive, nil }
func (f *fakeDev) Delete(ctx context.Context, ws string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, ws)
	return nil
}

type fakeGuest struct {
	mu   sync.Mutex
	cmds []GuestCommand
	rep  GuestReply
}

func (f *fakeGuest) Send(ctx context.Context, h Handle, c GuestCommand) (GuestReply, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cmds = append(f.cmds, c)
	return f.rep, nil
}

func newTestManager(t *testing.T, hv Hypervisor, dev DevOps, g GuestChannel) *Manager {
	t.Helper()
	dir := t.TempDir()
	m, err := NewManager(Options{DataDir: filepath.Join(dir, "sb"), Images: NewImageStore(filepath.Join(dir, "img"), nil),
		Hypervisor: hv, Dev: dev, Guest: g, Caps: Caps{Enabled: true}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	return m
}

func put(m *Manager, r *record) {
	m.mu.Lock()
	m.boxes[r.ID] = r
	m.mu.Unlock()
}

func snap(m *Manager, id string) record {
	m.mu.Lock()
	defer m.mu.Unlock()
	return *m.boxes[id]
}

func TestRebootTaskAndDriveDefaults(t *testing.T) {
	b := bootInfoFrom(Task{SandboxID: "s", Hostname: "h", Lifecycle: LifecyclePersistent, SandboxKind: SandboxDevcontainer,
		Devcontainer: &Devcontainer{Template: "go"}, SSHPublicKeys: []string{"ssh-ed25519 A x"}})
	if b.DriveMode != "rw" || b.Lifecycle != LifecyclePersistent || b.SandboxKind != SandboxDevcontainer {
		t.Fatalf("%+v", b)
	}
	rt := rebootTask(*b, Task{TaskID: "r1", SandboxID: "s", SetupKey: "NEWKEY", DriveToken: "dt"})
	if rt.Kind != KindReset || rt.SetupKey != "NEWKEY" || rt.DriveToken != "dt" || !rt.keepData || !rt.IsDev() {
		t.Fatalf("%+v", rt)
	}
	e := bootInfoFrom(Task{SandboxID: "s", Hostname: "h"})
	if e.DriveMode != "ro" || e.Lifecycle != LifecycleEphemeral {
		t.Fatalf("%+v", e)
	}
	if rebootTask(*e, Task{TaskID: "r"}).keepData {
		t.Fatal("ephemeral must never keep data")
	}
	if driveWritable(Task{DriveMode: "ro", Lifecycle: LifecyclePersistent}) {
		t.Fatal("explicit ro wins")
	}
}

func TestEphemeralGoneIsWipedAndAsksForKey(t *testing.T) {
	hv := &fakeHyp{}
	m := newTestManager(t, hv, nil, nil)
	if err := os.MkdirAll(m.boxDir("sb1"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.diskPath("sb1"), []byte("disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	put(m, &record{ID: "sb1", State: StateRunning, Kind: SandboxVM, Lifecycle: LifecycleEphemeral,
		Handle: Handle{Label: "l1"}, Boot: &BootInfo{Hostname: "h"}})
	m.Resume(0)
	r := snap(m, "sb1")
	if r.State != StateProvisioning || !r.AwaitKey || r.Handle.Label != "" {
		t.Fatalf("%+v", r)
	}
	if _, err := os.Stat(m.diskPath("sb1")); !os.IsNotExist(err) {
		t.Fatal("ephemeral disk must be wiped after the VM is gone")
	}
}

func TestPersistentDevGoneKeepsWorkspace(t *testing.T) {
	dev := &fakeDev{}
	m := newTestManager(t, &fakeHyp{}, dev, nil)
	put(m, &record{ID: "sb2", State: StateRunning, Kind: SandboxDevcontainer, Lifecycle: LifecyclePersistent,
		Workspace: "nexal-sb2", Boot: &BootInfo{Hostname: "h"}})
	m.Resume(0)
	r := snap(m, "sb2")
	if !r.AwaitKey || r.State != StateProvisioning {
		t.Fatalf("%+v", r)
	}
	if len(dev.deleted) != 0 {
		t.Fatalf("persistent workspace must not be deleted: %v", dev.deleted)
	}
}

func TestEphemeralDevGoneIsDeleted(t *testing.T) {
	dev := &fakeDev{}
	m := newTestManager(t, &fakeHyp{}, dev, nil)
	put(m, &record{ID: "sb3", State: StateRunning, Kind: SandboxDevcontainer, Lifecycle: LifecycleEphemeral,
		Workspace: "nexal-sb3", Boot: &BootInfo{Hostname: "h"}})
	m.Resume(0)
	if len(dev.deleted) == 0 || dev.deleted[0] != "nexal-sb3" {
		t.Fatalf("deleted %v", dev.deleted)
	}
	if r := snap(m, "sb3"); !r.AwaitKey {
		t.Fatalf("%+v", r)
	}
}

func TestLongSleepAsksForKeyShortDoesNot(t *testing.T) {
	hv := &fakeHyp{alive: map[string]bool{"l1": true, "l2": true}}
	m := newTestManager(t, hv, nil, &fakeGuest{rep: GuestReply{OK: true, Connected: true}})
	put(m, &record{ID: "a", State: StatePaused, Kind: SandboxVM, Lifecycle: LifecycleEphemeral, Handle: Handle{Label: "l1"}})
	put(m, &record{ID: "b", State: StatePaused, Kind: SandboxVM, Lifecycle: LifecycleEphemeral, Handle: Handle{Label: "l2"}})
	m.Resume(rejoinAfterGap + time.Minute)
	if r := snap(m, "a"); !r.AwaitKey || r.State != StateRunning {
		t.Fatalf("a: %+v", r)
	}
	m2 := newTestManager(t, hv, nil, &fakeGuest{rep: GuestReply{OK: true, Connected: true}})
	put(m2, &record{ID: "b", State: StatePaused, Kind: SandboxVM, Lifecycle: LifecycleEphemeral, Handle: Handle{Label: "l2"}})
	m2.Resume(2 * time.Minute)
	if r := snap(m2, "b"); r.AwaitKey || r.State != StateRunning {
		t.Fatalf("short sleep must resume quietly: %+v", r)
	}
}

func TestSuspendPausesRunningOnly(t *testing.T) {
	m := newTestManager(t, &fakeHyp{}, nil, nil)
	put(m, &record{ID: "r", State: StateRunning})
	put(m, &record{ID: "f", State: StateFailed})
	m.Suspend()
	if snap(m, "r").State != StatePaused || snap(m, "f").State != StateFailed {
		t.Fatal("only running sandboxes pause")
	}
}

func TestRejoinInPlaceOnLivePersistentVM(t *testing.T) {
	hv := &fakeHyp{alive: map[string]bool{"l1": true}}
	g := &fakeGuest{rep: GuestReply{OK: true, MeshIP: "100.64.0.9"}}
	m := newTestManager(t, hv, nil, g)
	put(m, &record{ID: "sb4", State: StateRunning, Kind: SandboxVM, Lifecycle: LifecyclePersistent, AwaitKey: true,
		Handle: Handle{Label: "l1"}, Boot: &BootInfo{Hostname: "h"}})
	m.startRejoin(context.Background(), Task{TaskID: "sbt_r", SandboxID: "sb4", Kind: KindRejoin, SetupKey: "FRESH"})
	m.wg.Wait()
	r := snap(m, "sb4")
	if r.AwaitKey || r.MeshIP != "100.64.0.9" || r.State != StateRunning {
		t.Fatalf("%+v", r)
	}
	if len(g.cmds) != 1 || g.cmds[0].Op != GuestOpMeshRejoin || g.cmds[0].Key != "FRESH" {
		t.Fatalf("%v", g.cmds)
	}
	// A repeat of the same task (at-least-once delivery) does nothing.
	m.startRejoin(context.Background(), Task{TaskID: "sbt_r", SandboxID: "sb4", Kind: KindRejoin, SetupKey: "FRESH"})
	m.wg.Wait()
	if len(g.cmds) != 1 {
		t.Fatal("repeat must be ignored")
	}
}

func TestVNCPasswordTask(t *testing.T) {
	g := &fakeGuest{rep: GuestReply{OK: true}}
	m := newTestManager(t, &fakeHyp{}, nil, g)
	put(m, &record{ID: "sb5", State: StateRunning, Kind: SandboxVM, Handle: Handle{Label: "l"}})
	m.startVNC(Task{TaskID: "sbt_v", SandboxID: "sb5", Kind: KindVNCPassword, Password: "abcd1234"})
	m.wg.Wait()
	if len(g.cmds) != 1 || g.cmds[0].Op != GuestOpVNCPassword || g.cmds[0].Password != "abcd1234" {
		t.Fatalf("%v", g.cmds)
	}
	m.startVNC(Task{TaskID: "sbt_v2", SandboxID: "sb5", Kind: KindVNCPassword, Password: "bad pw"})
	m.startVNC(Task{TaskID: "sbt_v3", SandboxID: "nope", Kind: KindVNCPassword, Password: "abcd1234"})
	m.wg.Wait()
	if len(g.cmds) != 1 {
		t.Fatal("invalid password or unknown sandbox must send nothing")
	}
}

func TestStopKeepsDiskAndStartRestarts(t *testing.T) {
	hv := &fakeHyp{alive: map[string]bool{"l1": true}}
	g := &fakeGuest{rep: GuestReply{OK: true, Connected: true, MeshIP: "100.64.0.7"}}
	m := newTestManager(t, hv, nil, g)
	quickStop(m)
	put(m, &record{ID: "sbp", State: StateRunning, Kind: SandboxVM, Lifecycle: LifecyclePersistent,
		Handle: Handle{Label: "l1"}, Boot: &BootInfo{Hostname: "h"}})
	put(m, &record{ID: "sbe", State: StateRunning, Kind: SandboxVM, Lifecycle: LifecycleEphemeral, Handle: Handle{Label: "l2"}})
	if err := os.MkdirAll(m.boxDir("sbp"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.diskPath("sbp"), []byte("disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Stop("sbe"); err == nil {
		t.Fatal("ephemeral stop must be refused")
	}
	if err := m.Start("sbp"); err == nil {
		t.Fatal("start of a running sandbox must be refused")
	}
	if err := m.Stop("sbp"); err != nil {
		t.Fatal(err)
	}
	m.wg.Wait()
	r := snap(m, "sbp")
	if r.State != StateStopped || r.Handle.Label != "" || r.busy {
		t.Fatalf("%+v", r)
	}
	if _, err := os.Stat(m.diskPath("sbp")); err != nil {
		t.Fatal("disk must survive a stop")
	}
	if err := m.Start("sbp"); err != nil {
		t.Fatal(err)
	}
	m.wg.Wait()
	r = snap(m, "sbp")
	if r.State != StateRunning || r.MeshIP != "100.64.0.7" || hv.starts != 1 {
		t.Fatalf("%+v starts=%d", r, hv.starts)
	}
}

func TestStopStartRequests(t *testing.T) {
	m := newTestManager(t, &fakeHyp{alive: map[string]bool{"l1": true}}, nil, &fakeGuest{rep: GuestReply{OK: true, Connected: true}})
	quickStop(m)
	put(m, &record{ID: "sbp", State: StateRunning, Kind: SandboxVM, Lifecycle: LifecyclePersistent,
		Handle: Handle{Label: "l1"}, Boot: &BootInfo{Hostname: "h"}})
	put(m, &record{ID: "sbe", State: StateRunning, Kind: SandboxVM, Lifecycle: LifecycleEphemeral})
	_ = os.MkdirAll(m.boxDir("sbp"), 0o700)
	_ = os.WriteFile(m.diskPath("sbp"), []byte("d"), 0o600)
	_ = os.MkdirAll(m.stopRequestsDir(), 0o700)
	for _, id := range []string{"sbp", "sbe"} {
		_ = os.WriteFile(filepath.Join(m.stopRequestsDir(), id), nil, 0o600)
	}
	if n := m.ProcessStopRequests(); n != 1 {
		t.Fatalf("stopped %d, want 1", n)
	}
	m.wg.Wait()
	if _, err := os.Lstat(filepath.Join(m.stopRequestsDir(), "sbe")); err == nil {
		t.Error("refused ephemeral request must be dropped")
	}
	_ = os.MkdirAll(m.startRequestsDir(), 0o700)
	_ = os.WriteFile(filepath.Join(m.startRequestsDir(), "sbp"), nil, 0o600)
	if n := m.ProcessStartRequests(); n != 1 {
		t.Fatalf("started %d, want 1", n)
	}
	m.wg.Wait()
	if snap(m, "sbp").State != StateRunning {
		t.Fatal("not running after start")
	}
}

type rejectStoppedCoord struct{ recCoord }

func (c *rejectStoppedCoord) ReportSandboxState(ctx context.Context, h string, r StateReport) error {
	_ = c.recCoord.ReportSandboxState(ctx, h, r)
	if r.State == StateStopped {
		return os.ErrInvalid // an older coordinator answers 400 invalid_schema
	}
	return nil
}

func TestStopStartReportToCoordinator(t *testing.T) {
	for _, reject := range []bool{false, true} {
		var c Coordinator
		var reps func() []StateReport
		if reject {
			rc := &rejectStoppedCoord{}
			c, reps = rc, rc.all
		} else {
			rc := &recCoord{}
			c, reps = rc, rc.all
		}
		m := newTestManager(t, &fakeHyp{alive: map[string]bool{"l1": true}}, nil, &fakeGuest{rep: GuestReply{OK: true, Connected: true, MeshIP: "100.64.0.7"}})
		withCoord(m, c)
		quickStop(m)
		put(m, &record{ID: "sbp", State: StateRunning, Kind: SandboxVM, Lifecycle: LifecyclePersistent,
			Handle: Handle{Label: "l1"}, Boot: &BootInfo{Hostname: "h"}})
		_ = os.MkdirAll(m.boxDir("sbp"), 0o700)
		_ = os.WriteFile(m.diskPath("sbp"), []byte("d"), 0o600)
		if err := m.Stop("sbp"); err != nil {
			t.Fatal(err)
		}
		m.wg.Wait()
		if snap(m, "sbp").State != StateStopped {
			t.Fatalf("reject=%v: not stopped locally", reject)
		}
		if err := m.Start("sbp"); err != nil {
			t.Fatal(err)
		}
		m.wg.Wait()
		var got []State
		for _, r := range reps() {
			got = append(got, r.State)
		}
		if len(got) != 2 || got[0] != StateStopped || got[1] != StateRunning {
			t.Fatalf("reject=%v: reports %v, want [stopped running]", reject, got)
		}
		if snap(m, "sbp").State != StateRunning {
			t.Fatalf("reject=%v: not running after start", reject)
		}
	}
}

// quickStop shortens the ACPI grace period so a fake VM that never exits is force-killed at once.
func quickStop(m *Manager) {
	m.mu.Lock()
	m.caps.StopGrace = time.Millisecond
	m.mu.Unlock()
}

type powerCoord struct {
	mu                  sync.Mutex
	host                string
	awake, batt, called bool
}

func (c *powerCoord) SandboxTasks(ctx context.Context, hostID string) ([]Task, error) {
	return nil, nil
}
func (c *powerCoord) ReportSandboxState(ctx context.Context, hostID string, r StateReport) error {
	return nil
}
func (c *powerCoord) ReportSandboxHostingState(ctx context.Context, hostID string, awake, onBattery bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.host, c.awake, c.batt, c.called = hostID, awake, onBattery, true
	return nil
}

// reportPower is a no-op without a host ID or a coordinator that implements
// HostingStateReporter, and forwards the flags otherwise.
func TestReportPowerGuardsAndForwards(t *testing.T) {
	m := newTestManager(t, &fakeHyp{}, &fakeDev{}, &fakeGuest{})
	pc := &powerCoord{}
	m.mu.Lock()
	m.coord = pc
	m.mu.Unlock()
	if err := m.reportPower(context.Background(), true, true); err != nil || pc.called {
		t.Fatalf("no host ID must skip: err=%v called=%v", err, pc.called)
	}
	m.mu.Lock()
	m.hostID = "h1"
	m.mu.Unlock()
	if err := m.reportPower(context.Background(), false, true); err != nil {
		t.Fatal(err)
	}
	if !pc.called || pc.host != "h1" || pc.awake || !pc.batt {
		t.Fatalf("%+v", pc)
	}
	// A coordinator without the optional interface is silently skipped.
	m.mu.Lock()
	m.coord = nil
	m.mu.Unlock()
	if err := m.reportPower(context.Background(), true, false); err != nil {
		t.Fatal(err)
	}
}

func TestListSortedAndUsageCountsOnlyActive(t *testing.T) {
	m := newTestManager(t, &fakeHyp{}, nil, nil)
	put(m, &record{ID: "b", State: StateRunning, Size: Size{CPUs: 2, MemoryMB: 1024}})
	put(m, &record{ID: "a", State: StatePaused, Size: Size{CPUs: 1, MemoryMB: 512}})
	put(m, &record{ID: "c", State: StateStopped, Size: Size{CPUs: 8, MemoryMB: 8192}})
	put(m, &record{ID: "d", State: StateFailed, Size: Size{CPUs: 4, MemoryMB: 4096}})

	got := m.List()
	if len(got) != 4 || got[0].SandboxID != "a" || got[1].SandboxID != "b" || got[2].SandboxID != "c" || got[3].SandboxID != "d" {
		t.Fatalf("List not sorted by id: %+v", got)
	}
	if got[0].State != StatePaused || got[1].Size.CPUs != 2 {
		t.Fatalf("List lost fields: %+v", got)
	}

	m.mu.Lock()
	u := m.usageLocked()
	m.mu.Unlock()
	if u.Count != 2 || u.CPUs != 3 || u.MemoryMB != 1536 {
		t.Fatalf("usage must count only active sandboxes: %+v", u)
	}
}

func TestRemoveBoxFilesErr(t *testing.T) {
	dev := &fakeDev{}
	m := newTestManager(t, &fakeHyp{}, dev, nil)
	if err := m.removeBoxFilesErr("../escape"); err == nil || len(dev.deleted) != 0 {
		t.Fatalf("invalid id must be rejected before any cleanup: err=%v deleted=%v", err, dev.deleted)
	}
	if err := os.MkdirAll(m.boxDir("sb1"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.diskPath("sb1"), []byte("disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	put(m, &record{ID: "sb1", Workspace: "ws1"})
	if err := m.removeBoxFilesErr("sb1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(m.boxDir("sb1")); !os.IsNotExist(err) {
		t.Fatalf("box dir should be gone: %v", err)
	}
	if len(dev.deleted) != 1 || dev.deleted[0] != "ws1" {
		t.Fatalf("dev workspace should be deleted: %v", dev.deleted)
	}
	// no workspace recorded: only files are removed, Dev is untouched
	put(m, &record{ID: "sb2"})
	if err := m.removeBoxFilesErr("sb2"); err != nil || len(dev.deleted) != 1 {
		t.Fatalf("err=%v deleted=%v", err, dev.deleted)
	}
}

func TestHeartbeatThrottlesAndSkipsBusyAndIdleSandboxes(t *testing.T) {
	m := newTestManager(t, &fakeHyp{}, nil, nil)
	now := time.Unix(1_000_000, 0)
	m.opts.Now = func() time.Time { return now }
	put(m, &record{ID: "run", State: StateRunning})
	put(m, &record{ID: "key", State: StateProvisioning, AwaitKey: true})
	put(m, &record{ID: "busy", State: StateRunning, busy: true})
	put(m, &record{ID: "stopped", State: StateStopped})

	m.heartbeat()
	m.wg.Wait()
	m.mu.Lock()
	if !m.lastHB.Equal(now) || m.hbBusy {
		t.Fatalf("first heartbeat must stamp the time and release the busy flag: lastHB=%v busy=%v", m.lastHB, m.hbBusy)
	}
	m.mu.Unlock()

	// Within heartbeatEvery nothing is re-sent, so the stamp stays put.
	now = now.Add(heartbeatEvery - time.Second)
	m.heartbeat()
	m.wg.Wait()
	m.mu.Lock()
	if !m.lastHB.Equal(time.Unix(1_000_000, 0)) {
		t.Fatalf("heartbeat inside the interval must be skipped, lastHB=%v", m.lastHB)
	}
	m.mu.Unlock()

	// Once the interval has elapsed it runs again.
	now = now.Add(2 * time.Second)
	m.heartbeat()
	m.wg.Wait()
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.lastHB.Equal(now) {
		t.Fatalf("heartbeat after the interval must run, lastHB=%v", m.lastHB)
	}
}

func TestRecoverReconcilesEveryPersistedSandbox(t *testing.T) {
	m := newTestManager(t, &fakeHyp{}, nil, nil)
	for _, id := range []string{"sb1", "sb2"} {
		if err := os.MkdirAll(m.boxDir(id), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(m.diskPath(id), []byte("disk"), 0o600); err != nil {
			t.Fatal(err)
		}
		put(m, &record{ID: id, State: StateRunning, Kind: SandboxVM, Lifecycle: LifecycleEphemeral,
			Handle: Handle{Label: "l-" + id}, Boot: &BootInfo{Hostname: "h"}})
	}
	m.recover()
	for _, id := range []string{"sb1", "sb2"} {
		if r := snap(m, id); r.State != StateProvisioning || !r.AwaitKey {
			t.Fatalf("%s not reconciled after restart: %+v", id, r)
		}
		if _, err := os.Stat(m.diskPath(id)); !os.IsNotExist(err) {
			t.Fatalf("%s: ephemeral disk must be wiped when its VM is gone", id)
		}
	}
}

type errGuest struct{ err error }

func (e errGuest) Send(context.Context, Handle, GuestCommand) (GuestReply, error) {
	return GuestReply{}, e.err
}

func TestRejoinVMAppliesTheKeyThroughTheGuestOfALiveVM(t *testing.T) {
	g := &fakeGuest{rep: GuestReply{MeshIP: "100.64.0.9"}}
	m := newTestManager(t, &fakeHyp{}, nil, g)
	put(m, &record{ID: "sb1", State: StateRunning, Kind: SandboxVM, AwaitKey: true, Handle: Handle{Label: "l-sb1"}})

	m.rejoinVM(context.Background(), Task{TaskID: "t1", SandboxID: "sb1", SetupKey: "key"}, true)

	if len(g.cmds) != 1 || g.cmds[0].Op != GuestOpMeshRejoin || g.cmds[0].Key != "key" {
		t.Fatalf("guest must get exactly one mesh rejoin carrying the key: %+v", g.cmds)
	}
	if r := snap(m, "sb1"); r.AwaitKey || r.State != StateRunning || r.MeshIP != "100.64.0.9" {
		t.Fatalf("a successful rejoin must clear AwaitKey and record the mesh IP: %+v", r)
	}
}

func TestRejoinVMAsksForAFreshKeyWhenTheGuestRefuses(t *testing.T) {
	m := newTestManager(t, &fakeHyp{}, nil, errGuest{err: errors.New("guest unreachable")})
	put(m, &record{ID: "sb1", State: StateRunning, Kind: SandboxVM, Handle: Handle{Label: "l-sb1"}})

	m.rejoinVM(context.Background(), Task{TaskID: "t1", SandboxID: "sb1", SetupKey: "key"}, true)

	if r := snap(m, "sb1"); !r.AwaitKey || r.State != StateRunning {
		t.Fatalf("a failed rejoin must leave the sandbox awaiting a fresh key: %+v", r)
	}
}

func TestRejoinVMAsksForAFreshKeyWhenAStoppedVMCannotRestart(t *testing.T) {
	g := &fakeGuest{}
	m := newTestManager(t, &fakeHyp{}, nil, g)
	// No Boot info, so the restart cannot proceed and the guest must never be asked.
	put(m, &record{ID: "sb1", State: StateRunning, Kind: SandboxVM})

	m.rejoinVM(context.Background(), Task{TaskID: "t1", SandboxID: "sb1", SetupKey: "key"}, false)

	if len(g.cmds) != 0 {
		t.Fatalf("guest must not be contacted when the VM could not restart: %+v", g.cmds)
	}
	if r := snap(m, "sb1"); !r.AwaitKey {
		t.Fatalf("a failed restart must leave the sandbox awaiting a fresh key: %+v", r)
	}
}

// RunPower reports the hosting state on its first tick (an awake lid, so
// awake=true) and returns once its context ends.
func TestRunPowerReportsAwakeAndStopsOnCancel(t *testing.T) {
	m := newTestManager(t, &fakeHyp{}, &fakeDev{}, &fakeGuest{})
	m.opts.Lid = func(context.Context) (bool, bool) { return false, true }
	pc := &powerCoord{}
	m.mu.Lock()
	m.coord = pc
	m.hostID = "h1"
	m.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.RunPower(ctx); close(done) }()

	deadline := time.Now().Add(10 * time.Second)
	for {
		pc.mu.Lock()
		called, host, awake := pc.called, pc.host, pc.awake
		pc.mu.Unlock()
		if called {
			if host != "h1" || !awake {
				t.Fatalf("first report: host=%q awake=%v", host, awake)
			}
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("RunPower never reported hosting state")
		}
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("RunPower did not return after ctx cancel")
	}
}

// A closed lid on the first tick announces sleep: the first hosting report
// must carry awake=false, not the optimistic default.
func TestRunPowerReportsAsleepWhenLidIsClosed(t *testing.T) {
	m := newTestManager(t, &fakeHyp{}, &fakeDev{}, &fakeGuest{})
	m.opts.Lid = func(context.Context) (bool, bool) { return true, true }
	pc := &powerCoord{}
	m.mu.Lock()
	m.coord = pc
	m.hostID = "h1"
	m.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.RunPower(ctx); close(done) }()
	defer func() {
		cancel()
		<-done
	}()

	deadline := time.Now().Add(10 * time.Second)
	for {
		pc.mu.Lock()
		called, awake := pc.called, pc.awake
		pc.mu.Unlock()
		if called {
			if awake {
				t.Fatal("closed lid must be reported as awake=false")
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("RunPower never reported hosting state")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestStopStartRefusalBranches(t *testing.T) {
	m := newTestManager(t, &fakeHyp{}, nil, nil)
	put(m, &record{ID: "dev1", State: StateRunning, Kind: SandboxDevcontainer, Lifecycle: LifecyclePersistent})
	put(m, &record{ID: "stopped1", State: StateStopped, Kind: SandboxVM, Lifecycle: LifecyclePersistent})
	put(m, &record{ID: "prov1", State: StateProvisioning, Kind: SandboxVM, Lifecycle: LifecyclePersistent})
	put(m, &record{ID: "busy1", State: StateRunning, Kind: SandboxVM, Lifecycle: LifecyclePersistent, busy: true})
	put(m, &record{ID: "busy2", State: StateStopped, Kind: SandboxVM, Lifecycle: LifecyclePersistent, busy: true})

	stops := []struct{ id, want string }{
		{"bad id!", "invalid sandbox id"},
		{"nosuch", "sandbox unknown"},
		{"dev1", "dev container"},
		{"prov1", "sandbox is "},
		{"busy1", "busy"},
	}
	for _, c := range stops {
		if err := m.Stop(c.id); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("Stop(%q) = %v, want error containing %q", c.id, err, c.want)
		}
	}
	// Stopping an already-stopped sandbox is an idempotent no-op.
	if err := m.Stop("stopped1"); err != nil {
		t.Errorf("Stop of a stopped sandbox = %v, want nil", err)
	}

	starts := []struct{ id, want string }{
		{"bad id!", "invalid sandbox id"},
		{"nosuch", "sandbox unknown"},
		{"prov1", "not stopped"},
		{"busy2", "busy"},
	}
	for _, c := range starts {
		if err := m.Start(c.id); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("Start(%q) = %v, want error containing %q", c.id, err, c.want)
		}
	}
	for _, id := range []string{"dev1", "prov1", "busy1", "busy2"} {
		if r := snap(m, id); r.State == StateStopping {
			t.Errorf("%s: a refused call must not change state, got %s", id, r.State)
		}
	}
}

// probeMesh must stop quietly when the manager shuts down mid-probe: a closing
// manager is not evidence that the peer was dropped, so it must not flag the
// sandbox as needing a fresh key.
func TestProbeMeshStopsOnCloseWithoutAskingForKey(t *testing.T) {
	m := newTestManager(t, &fakeHyp{}, nil, &fakeGuest{rep: GuestReply{Connected: false}})
	put(m, &record{ID: "sb1", State: StateRunning, Kind: SandboxVM, Handle: Handle{Label: "l1"}})
	m.probeMesh("sb1")

	done := make(chan struct{})
	go func() { m.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not wait out the cancelled probe promptly")
	}
	if snap(m, "sb1").AwaitKey {
		t.Fatal("cancelled probe must not mark the sandbox as awaiting a key")
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached in time")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A VM whose mesh never reconnects after a wake is flagged as needing a fresh key.
func TestProbeMeshFlagsAwaitKeyWhenMeshNeverReturns(t *testing.T) {
	old := meshProbeInterval
	meshProbeInterval = time.Millisecond
	t.Cleanup(func() { meshProbeInterval = old })
	m := newTestManager(t, &fakeHyp{}, nil, &fakeGuest{rep: GuestReply{Connected: false}})
	put(m, &record{ID: "sb1", State: StateRunning, Kind: SandboxVM, Handle: Handle{Label: "l1"}})
	m.probeMesh("sb1")
	waitFor(t, func() bool { m.mu.Lock(); defer m.mu.Unlock(); return m.boxes["sb1"].AwaitKey })
}

// A reconnected mesh ends the probe without asking for a key.
func TestProbeMeshHealthyMeshDoesNotAskForKey(t *testing.T) {
	old := meshProbeInterval
	meshProbeInterval = time.Millisecond
	t.Cleanup(func() { meshProbeInterval = old })
	g := &fakeGuest{rep: GuestReply{Connected: true}}
	m := newTestManager(t, &fakeHyp{}, nil, g)
	put(m, &record{ID: "sb1", State: StateRunning, Kind: SandboxVM, Handle: Handle{Label: "l1"}})
	m.probeMesh("sb1")
	waitFor(t, func() bool { g.mu.Lock(); defer g.mu.Unlock(); return len(g.cmds) > 0 })
	m.Close() // waits for the probe goroutine
	if snap(m, "sb1").AwaitKey {
		t.Fatal("healthy mesh must not mark the sandbox as awaiting a key")
	}
}

func TestReconcileFailsInterruptedProvisioningAndStopping(t *testing.T) {
	m := newTestManager(t, &fakeHyp{}, nil, nil)
	put(m, &record{ID: "p", State: StateProvisioning, Kind: SandboxVM, Lifecycle: LifecycleEphemeral})
	put(m, &record{ID: "s", State: StateStopping, Kind: SandboxVM, Lifecycle: LifecyclePersistent})
	m.reconcile(context.Background(), "p", 0)
	m.reconcile(context.Background(), "s", 0)
	for _, id := range []string{"p", "s"} {
		if r := snap(m, id); r.State != StateFailed {
			t.Fatalf("%s: interrupted work must fail after a restart: %+v", id, r)
		}
	}
}

func TestReconcileLeavesBusyAwaitingAndTerminalSandboxesAlone(t *testing.T) {
	m := newTestManager(t, &fakeHyp{}, nil, nil)
	put(m, &record{ID: "busy", State: StateProvisioning, busy: true})
	put(m, &record{ID: "await", State: StateProvisioning, AwaitKey: true})
	put(m, &record{ID: "failed", State: StateFailed})
	for _, id := range []string{"busy", "await", "failed", "missing"} {
		m.reconcile(context.Background(), id, 0)
	}
	if snap(m, "busy").State != StateProvisioning || snap(m, "await").State != StateProvisioning || snap(m, "failed").State != StateFailed {
		t.Fatal("busy, key-awaiting and terminal sandboxes must not be touched")
	}
}

func TestOnGoneIgnoresBusyAndUnknownBoxes(t *testing.T) {
	hv := &fakeHyp{}
	m := newTestManager(t, hv, nil, nil)
	m.onGone(context.Background(), "nope") // unknown id: must not panic
	put(m, &record{ID: "busy", State: StateRunning, Kind: SandboxVM, Lifecycle: LifecycleEphemeral,
		Handle: Handle{Label: "l-busy"}, busy: true})
	m.onGone(context.Background(), "busy")
	r := snap(m, "busy")
	if r.State != StateRunning || r.Handle.Label != "l-busy" || r.AwaitKey {
		t.Fatalf("busy box must be left alone: %+v", r)
	}
	if len(hv.killed) != 0 {
		t.Fatalf("busy box VM killed: %v", hv.killed)
	}
}

func TestOnGoneDevcontainerNeverKillsVMAndAsksForKey(t *testing.T) {
	for _, lc := range []Lifecycle{LifecycleEphemeral, LifecyclePersistent} {
		hv := &fakeHyp{}
		m := newTestManager(t, hv, nil, nil)
		put(m, &record{ID: "dev", State: StateRunning, Kind: SandboxDevcontainer, Lifecycle: lc,
			Handle: Handle{Label: "dc"}, Boot: &BootInfo{Hostname: "h"}})
		m.onGone(context.Background(), "dev")
		r := snap(m, "dev")
		if r.State != StateProvisioning || !r.AwaitKey {
			t.Fatalf("%s: %+v", lc, r)
		}
		if len(hv.killed) != 0 {
			t.Fatalf("%s: dev container must not go through the VM hypervisor: %v", lc, hv.killed)
		}
	}
}

func TestDriveWritableDecisionMatrix(t *testing.T) {
	cases := []struct {
		name string
		task Task
		want bool
	}{
		{"explicit rw on ephemeral", Task{DriveMode: "rw", Lifecycle: LifecycleEphemeral}, true},
		{"explicit rw on persistent", Task{DriveMode: "rw", Lifecycle: LifecyclePersistent}, true},
		{"explicit ro on ephemeral", Task{DriveMode: "ro", Lifecycle: LifecycleEphemeral}, false},
		{"explicit ro on persistent", Task{DriveMode: "ro", Lifecycle: LifecyclePersistent}, false},
		{"default persistent is writable", Task{Lifecycle: LifecyclePersistent}, true},
		{"default ephemeral is read-only", Task{Lifecycle: LifecycleEphemeral}, false},
		{"zero task is read-only", Task{}, false},
		{"unknown mode falls back to lifecycle (persistent)", Task{DriveMode: "bogus", Lifecycle: LifecyclePersistent}, true},
		{"unknown mode falls back to lifecycle (ephemeral)", Task{DriveMode: "bogus", Lifecycle: LifecycleEphemeral}, false},
	}
	for _, c := range cases {
		if got := driveWritable(c.task); got != c.want {
			t.Errorf("%s: driveWritable = %v, want %v", c.name, got, c.want)
		}
		wantMode := "ro"
		if c.want {
			wantMode = "rw"
		}
		if got := driveModeOf(c.task); got != wantMode {
			t.Errorf("%s: driveModeOf = %q, want %q", c.name, got, wantMode)
		}
	}
}

func TestOnGonePersistentVMRestartsFromDisk(t *testing.T) {
	hv := &fakeHyp{}
	g := &fakeGuest{rep: GuestReply{Connected: true, MeshIP: "100.64.0.9"}}
	m := newTestManager(t, hv, nil, g)
	if err := os.MkdirAll(m.boxDir("pv"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.diskPath("pv"), []byte("disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	put(m, &record{ID: "pv", State: StateRunning, Kind: SandboxVM, Lifecycle: LifecyclePersistent,
		Handle: Handle{Label: "stale"}, Boot: &BootInfo{Hostname: "h"}})
	m.onGone(context.Background(), "pv")
	m.wg.Wait()
	r := snap(m, "pv")
	if r.State != StateRunning || r.AwaitKey || r.MeshIP != "100.64.0.9" || r.Handle.Label != "l-pv" || r.busy {
		t.Fatalf("persistent VM must come back running on its new handle: %+v", r)
	}
	if hv.starts != 1 || len(hv.killed) != 1 || hv.killed[0] != "stale" {
		t.Fatalf("want one restart after unloading the stale job: starts=%d killed=%v", hv.starts, hv.killed)
	}
	if _, err := os.Stat(m.diskPath("pv")); err != nil {
		t.Fatalf("a persistent disk must survive the restart: %v", err)
	}
}

func TestOnGonePersistentVMWithoutDiskAsksForKey(t *testing.T) {
	hv := &fakeHyp{}
	m := newTestManager(t, hv, nil, &fakeGuest{})
	put(m, &record{ID: "pv", State: StateRunning, Kind: SandboxVM, Lifecycle: LifecyclePersistent,
		Handle: Handle{Label: "stale"}, Boot: &BootInfo{Hostname: "h"}})
	m.onGone(context.Background(), "pv")
	m.wg.Wait()
	r := snap(m, "pv")
	if !r.AwaitKey || r.busy {
		t.Fatalf("a missing persistent disk must ask for a key and release the box: %+v", r)
	}
	if hv.starts != 0 {
		t.Fatalf("no VM may start without its persistent disk: starts=%d", hv.starts)
	}
}
