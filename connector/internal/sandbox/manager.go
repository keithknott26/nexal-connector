package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Options configures a Manager. Zero values get defaults; Coordinator may be
// bound later with BindCoordinator.
type Options struct {
	Caps        Caps
	DataDir     string // default ~/Library/Application Support/Nexal/sandboxes
	Host        Host
	Images      *ImageStore
	Hypervisor  Hypervisor
	Coordinator Coordinator
	ISO         ISOBuilder
	Logger      *slog.Logger
	Now         func() time.Time

	// Dev runs kind=devcontainer sandboxes; nil means dev containers are refused.
	Dev DevOps
	// Guest talks to running VMs (vnc-password, mesh rejoin); default SocketGuestChannel.
	Guest GuestChannel
	// HostingConfigPath is the Mac app's sandbox-hosting.json; it is re-read on
	// every poll so an opt-in change applies without a restart. Empty disables it.
	HostingConfigPath string
	// Lid reads the lid state for the sleep heuristic; default IORegLid.
	Lid LidReader
	// ContainersOnly refuses VM tasks (a Linux managed host: dev containers only).
	ContainersOnly bool
}

// record is the persisted view of one sandbox.
type record struct {
	ID             string      `json:"id"`
	State          State       `json:"state"`
	Size           Size        `json:"size"`
	Hostname       string      `json:"hostname"`
	Handle         Handle      `json:"handle"`
	MeshIP         string      `json:"meshIp,omitempty"`
	ExpiresAt      *time.Time  `json:"expiresAt,omitempty"`
	CleanupPending bool        `json:"cleanupPending,omitempty"`
	UpdatedAt      time.Time   `json:"updatedAt"`
	Kind           SandboxKind `json:"kind,omitempty"`
	Lifecycle      Lifecycle   `json:"lifecycle,omitempty"`
	Boot           *BootInfo   `json:"boot,omitempty"`
	HostKey        string      `json:"hostKey,omitempty"` // SHA256 fingerprint (historic name)
	// Fields the Mac app reads from state.json (ThrowawayHosting.swift); they are
	// derived or maintained here, never trusted on load.
	Name       string     `json:"name,omitempty"`
	Paused     bool       `json:"paused"`
	Persistent bool       `json:"persistent"`
	StartedAt  *time.Time `json:"startedAt,omitempty"`
	HostKeyPub string     `json:"hostKeyPub,omitempty"` // ssh-ed25519 public key as reported by the guest
	Workspace  string     `json:"workspace,omitempty"`  // dev container workspace id
	// DriveUnavailable is why the requested shared drive was not mounted (dev
	// containers). The coordinator's state report has no field for it yet, so it
	// is surfaced here (state.json) and in the connector log.
	DriveUnavailable string `json:"driveUnavailable,omitempty"`
	// AwaitKey: the mesh peer is gone; a rejoin task with a fresh key is needed.
	AwaitKey bool `json:"awaitKey,omitempty"`
	// LAN: the guest was given a second NIC on the Mac's LAN at first boot (its
	// network config names it lan0), so restarts keep the same two MAC addresses.
	// LanIP is that NIC's address as the guest last reported it.
	LAN   bool   `json:"lan,omitempty"`
	LanIP string `json:"lanIp,omitempty"`
	busy  bool   // an operation goroutine owns this sandbox; not persisted
	// bootDeadline is when awaitFirstBoot gives up, while the sandbox is still
	// StateProvisioning. Not persisted. Suspend/Resume only reconcile Running and
	// Paused sandboxes (see lifecycle.go), so without this a VM whose host sleeps
	// mid-boot gets no credit for the sleep time at all: the ticker (and the VM
	// itself) simply stop running, and the instant everything wakes, wall-clock
	// time has already blown the deadline -- an instant, console-empty "timed
	// out" failure no matter how little of the budget was actually used while
	// awake. Resume(gap) pushes this forward by the sleep duration so a VM that
	// was legitimately still booting gets its waiting time back.
	bootDeadline time.Time
}

// Manager turns coordinator tasks into running VMs and tears them down in order.
type Manager struct {
	opts Options
	caps Caps

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu        sync.Mutex
	coord     Coordinator
	hostID    string
	boxes     map[string]*record
	inflight  map[string]bool // task ids being handled
	recovered bool

	// appLast is the newest app-setup step per running VM. A plain "running" report clears progress at the
	// coordinator, so every running report sent while the install is still going carries this step too.
	appLast map[string]AppProgress

	// stoppedWarned: the "coordinator rejected stopped" warning was logged already.
	stoppedWarned bool

	cfgw    *configWatcher
	pub     *HostingConfig // last config read from the file, to publish
	pubDone bool
	pubNext time.Time
	lastHB  time.Time
	hbBusy  bool
	nudgeCh chan struct{}
}

// NewManager builds a Manager and loads persisted sandbox records.
func NewManager(o Options) (*Manager, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.Host == nil {
		o.Host = SystemHost{}
	}
	if o.ISO == nil {
		o.ISO = HdiutilISO
	}
	if o.Guest == nil {
		o.Guest = SocketGuestChannel{}
	}
	if o.Lid == nil {
		o.Lid = IORegLid
	}
	if o.DataDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		o.DataDir = filepath.Join(home, "Library", "Application Support", "Nexal", "sandboxes")
	}
	if o.Images == nil {
		dir, err := DefaultImageDir()
		if err != nil {
			return nil, err
		}
		o.Images = NewImageStore(dir, QCOW2Converter{})
	}
	if o.Hypervisor == nil {
		return nil, errors.New("hypervisor required")
	}
	if err := os.MkdirAll(o.DataDir, 0o700); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{opts: o, caps: o.Caps.Normalized(), ctx: ctx, cancel: cancel, coord: o.Coordinator,
		boxes: map[string]*record{}, inflight: map[string]bool{}, nudgeCh: make(chan struct{}, 1)}
	if o.HostingConfigPath != "" {
		m.cfgw = &configWatcher{path: o.HostingConfigPath}
	}
	if b, err := os.ReadFile(m.statePath()); err == nil {
		var recs []*record
		if err := json.Unmarshal(b, &recs); err != nil {
			cancel()
			return nil, errors.New("sandbox state file is invalid")
		}
		for _, r := range recs {
			if r != nil && ValidID(r.ID) {
				m.boxes[r.ID] = r
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		cancel()
		return nil, err
	}
	return m, nil
}

// SetCaps replaces the per-Mac limits (the owner changed a setting). Running
// sandboxes are not touched; new tasks see the new limits.
// Caps returns the current admission caps.
func (m *Manager) Caps() Caps {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.caps
}

func (m *Manager) SetCaps(c Caps) {
	m.mu.Lock()
	m.caps = c.Normalized()
	m.mu.Unlock()
}

// BindCoordinator installs the coordinator client if none was given.
func (m *Manager) BindCoordinator(c Coordinator) {
	m.mu.Lock()
	if m.coord == nil {
		m.coord = c
	}
	m.mu.Unlock()
}

// Close cancels in-flight provisioning and waits for operation goroutines.
// Running VMs are NOT stopped: they belong to their own launchd jobs and the
// next process adopts them from the state file.
func (m *Manager) Close() {
	m.cancel()
	m.wg.Wait()
}

// Snapshot is a read-only view for the Mac app's list of hosted VMs.
type Snapshot struct {
	SandboxID string      `json:"sandboxId"`
	State     State       `json:"state"`
	Hostname  string      `json:"hostname"`
	MeshIP    string      `json:"meshIp,omitempty"`
	Size      Size        `json:"size"`
	ExpiresAt *time.Time  `json:"expiresAt,omitempty"`
	Kind      SandboxKind `json:"kind,omitempty"`
	Lifecycle Lifecycle   `json:"lifecycle,omitempty"`
	AwaitKey  bool        `json:"awaitKey,omitempty"`
}

// List returns the sandboxes this Mac hosts, sorted by id.
func (m *Manager) List() []Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Snapshot, 0, len(m.boxes))
	for _, r := range m.boxes {
		out = append(out, Snapshot{SandboxID: r.ID, State: r.State, Hostname: r.Hostname, MeshIP: r.MeshIP,
			Size: r.Size, ExpiresAt: r.ExpiresAt, Kind: r.Kind, Lifecycle: r.Lifecycle, AwaitKey: r.AwaitKey})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SandboxID < out[j].SandboxID })
	return out
}

// Kill is the owner's kill switch: tear the sandbox down now, without waiting
// for a coordinator task.
func (m *Manager) Kill(id string) error {
	if !ValidID(id) {
		return errors.New("invalid sandbox id")
	}
	if !m.startTeardown("owner-kill-"+id, id) {
		return errors.New("sandbox is busy or unknown")
	}
	return nil
}

// Stop shuts a persistent VM down but keeps its disk, identity and host key: the
// state becomes "stopped" (local only; the coordinator is not told) until Start.
// Ephemeral sandboxes and dev containers are refused: they keep the destructive
// Kill behavior.
func (m *Manager) Stop(id string) error {
	if !ValidID(id) {
		return errors.New("invalid sandbox id")
	}
	m.mu.Lock()
	rec := m.boxes[id]
	switch {
	case rec == nil:
		m.mu.Unlock()
		return errors.New("sandbox unknown")
	case rec.Lifecycle != LifecyclePersistent:
		m.mu.Unlock()
		return errors.New("only a persistent sandbox can be stopped without deleting it")
	case rec.Kind == SandboxDevcontainer:
		m.mu.Unlock()
		return errors.New("stopping a dev container without deleting it is not supported")
	case rec.State == StateStopped:
		m.mu.Unlock()
		return nil
	case rec.State != StateRunning && rec.State != StatePaused:
		m.mu.Unlock()
		return fmt.Errorf("sandbox is %s", rec.State)
	case rec.busy:
		m.mu.Unlock()
		return errors.New("sandbox is busy")
	}
	if err := m.setStateLocked(rec, StateStopping); err != nil {
		m.mu.Unlock()
		return err
	}
	rec.busy = true
	h := rec.Handle
	m.mu.Unlock()
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer m.release("", id)
		m.stopVM(context.WithoutCancel(m.ctx), h)
		m.mu.Lock()
		if r := m.boxes[id]; r != nil {
			r.Handle = Handle{}
			r.AwaitKey = false
			_ = m.setStateLocked(r, StateStopped)
		}
		m.mu.Unlock()
		m.reportStopped(id)
	}()
	return nil
}

// reportStopped tells the coordinator the VM is stopped (disk kept). A coordinator
// that predates the "stopped" state rejects it; that is logged once and the
// sandbox simply stays "running" there while it is correct locally. One attempt
// per stop, one log line per process: nothing depends on it, and the running
// report after a Start corrects it.
func (m *Manager) reportStopped(id string) {
	m.mu.Lock()
	coord, hostID := m.coord, m.hostID
	m.mu.Unlock()
	if coord == nil || hostID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(m.ctx), 10*time.Second)
	defer cancel()
	if err := coord.ReportSandboxState(ctx, hostID, StateReport{SandboxID: id, State: StateStopped}); err != nil {
		m.mu.Lock()
		first := !m.stoppedWarned
		m.stoppedWarned = true
		m.mu.Unlock()
		if first {
			m.opts.Logger.Warn("coordinator did not accept the stopped state; stopping stays local", "sandbox", id, "error", err.Error())
		}
	}
}

// Start boots a stopped persistent VM again from its kept disk.
func (m *Manager) Start(id string) error {
	if !ValidID(id) {
		return errors.New("invalid sandbox id")
	}
	m.mu.Lock()
	rec := m.boxes[id]
	switch {
	case rec == nil:
		m.mu.Unlock()
		return errors.New("sandbox unknown")
	case rec.State != StateStopped:
		m.mu.Unlock()
		return fmt.Errorf("sandbox is %s, not stopped", rec.State)
	case rec.busy:
		m.mu.Unlock()
		return errors.New("sandbox is busy")
	}
	if err := m.setStateLocked(rec, StateProvisioning); err != nil {
		m.mu.Unlock()
		return err
	}
	rec.busy = true
	m.mu.Unlock()
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer m.release("", id)
		rep, err := m.restartVM(m.ctx, id)
		if err != nil {
			m.opts.Logger.Warn("start failed; sandbox stays stopped", "sandbox", id, "error", err.Error())
			m.mu.Lock()
			var h Handle
			if r := m.boxes[id]; r != nil {
				h = r.Handle
				_ = m.setStateLocked(r, StateStopped)
			}
			m.mu.Unlock()
			// The VM may be booted even though the guest agent never answered: stop it, so nothing is left
			// running that the app shows as stopped.
			if h.Label != "" {
				_ = m.opts.Hypervisor.Kill(m.ctx, h)
			}
			return
		}
		if rep.Connected {
			m.markRunning(id, rep.MeshIP, "")
			return
		}
		m.mu.Lock()
		if r := m.boxes[id]; r != nil {
			_ = m.setStateLocked(r, StateRunning)
		}
		m.mu.Unlock()
		m.markAwaitKey(id, "")
	}()
	return nil
}

// ---- paths ----

func (m *Manager) statePath() string { return filepath.Join(m.opts.DataDir, "state.json") }
func (m *Manager) boxDir(id string) string {
	return filepath.Join(m.opts.DataDir, "boxes", id)
}
func (m *Manager) diskPath(id string) string { return filepath.Join(m.boxDir(id), "disk.raw") }
func (m *Manager) seedDir(id string) string  { return filepath.Join(m.boxDir(id), "seed") }
func (m *Manager) seedISO(id string) string  { return filepath.Join(m.boxDir(id), "seed.iso") }
func (m *Manager) consoleLog(id string) string {
	return filepath.Join(m.boxDir(id), "console.log")
}

// saveLocked writes the state file atomically. Caller holds m.mu.
func (m *Manager) saveLocked() {
	recs := make([]*record, 0, len(m.boxes))
	for _, r := range m.boxes {
		r.Name, r.Paused, r.Persistent = r.Hostname, r.State == StatePaused, r.Lifecycle == LifecyclePersistent
		recs = append(recs, r)
	}
	sort.Slice(recs, func(i, j int) bool { return recs[i].ID < recs[j].ID })
	b, err := json.MarshalIndent(recs, "", "  ")
	if err != nil {
		m.opts.Logger.Warn("sandbox state marshal failed", "error", err.Error())
		return
	}
	tmp := m.statePath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		m.opts.Logger.Warn("sandbox state not saved", "error", err.Error())
		return
	}
	if err := os.Rename(tmp, m.statePath()); err != nil {
		m.opts.Logger.Warn("sandbox state not saved", "error", err.Error())
	}
}

// setStateLocked applies a legal transition. Caller holds m.mu.
func (m *Manager) setStateLocked(r *record, to State) error {
	if !CanTransition(r.State, to) {
		return fmt.Errorf("illegal sandbox transition %q -> %q", r.State, to)
	}
	m.opts.Logger.Debug("sandbox state", "sandbox", r.ID, "kind", string(r.Kind), "from", string(r.State), "to", string(to))
	r.State = to
	r.UpdatedAt = m.opts.Now()
	switch to {
	case StateProvisioning:
		r.StartedAt = nil
	case StateRunning:
		if r.StartedAt == nil {
			now := r.UpdatedAt
			r.StartedAt = &now
		}
	}
	m.saveLocked()
	return nil
}

// ---- coordinator I/O ----

func (m *Manager) report(r StateReport) {
	m.mu.Lock()
	coord, hostID := m.coord, m.hostID
	m.mu.Unlock()
	if coord == nil || hostID == "" {
		return
	}
	if r.State == StateRunning && r.Step == "" {
		m.mu.Lock()
		if p, ok := m.appLast[r.SandboxID]; ok {
			r.Step, r.Percent = p.Step, p.Percent
		}
		m.mu.Unlock()
	}
	// 600: a dev container failure carries the sidecar's own reason and log tail;
	// 200 used to cut it off right after the generic prefix.
	if len(r.Error) > 600 {
		r.Error = strings.ToValidUTF8(r.Error[:600], "")
	}
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(m.ctx), 10*time.Second)
		err = coord.ReportSandboxState(ctx, hostID, r)
		cancel()
		if err == nil {
			return
		}
		time.Sleep(time.Duration(attempt+1) * time.Second)
	}
	m.opts.Logger.Warn("sandbox state report failed", "sandbox", r.SandboxID, "state", string(r.State), "error", err.Error())
}

// Poll fetches tasks, dispatches them, and runs housekeeping (expiry, pending
// cleanup, recovery). The agent calls it every few seconds; it never blocks on
// long work, which runs in goroutines.
func (m *Manager) Poll(ctx context.Context, hostID string) error {
	m.refreshConfig(ctx, hostID)
	m.mu.Lock()
	m.hostID = hostID
	coord := m.coord
	enabled := m.caps.Enabled
	idle := len(m.boxes) == 0
	needRecover := !m.recovered
	m.recovered = true
	m.mu.Unlock()
	if coord == nil {
		return errors.New("sandbox coordinator not bound")
	}
	if needRecover {
		m.recover()
	}
	m.reap()
	if !enabled && idle {
		return nil // opted out and nothing to look after: stay off the network
	}
	m.heartbeat()
	tasks, err := coord.SandboxTasks(ctx, hostID)
	if err != nil {
		return err
	}
	// Deletes first: they free capacity for the creates behind them.
	sort.SliceStable(tasks, func(i, j int) bool { return tasks[i].Kind == KindDelete && tasks[j].Kind != KindDelete })
	for _, t := range tasks {
		m.dispatch(ctx, t)
	}
	return nil
}

func (m *Manager) usageLocked() Usage {
	var u Usage
	for _, r := range m.boxes {
		if r.State.Active() {
			u.Count++
			u.CPUs += r.Size.CPUs
			u.MemoryMB += r.Size.MemoryMB
		}
	}
	return u
}

func (m *Manager) dispatch(ctx context.Context, t Task) {
	if err := ValidateTask(t); err != nil {
		m.opts.Logger.Warn("sandbox task rejected", "task", t, "error", err.Error())
		return
	}
	m.opts.Logger.Debug("sandbox task received", "task", t)
	switch t.Kind {
	case KindDelete:
		m.startTeardown(t.TaskID, t.SandboxID)
	case KindCreate, KindReset:
		m.startBoot(ctx, t)
	case KindVNCPassword:
		m.startVNC(t)
	case KindRejoin:
		m.startRejoin(ctx, t)
	case KindStop:
		// The coordinator completes the task when the "stopped" report arrives. A refusal (unknown id,
		// busy, not persistent) is logged; the coordinator expires an unfinished task by itself.
		if err := m.Stop(t.SandboxID); err != nil {
			m.opts.Logger.Warn("remote stop refused", "sandbox", t.SandboxID, "error", err.Error())
		}
	case KindStart:
		if err := m.Start(t.SandboxID); err != nil {
			m.opts.Logger.Warn("remote start refused", "sandbox", t.SandboxID, "error", err.Error())
		}
	}
}

// ---- create / reset ----

func (m *Manager) startBoot(ctx context.Context, t Task) {
	dev := t.IsDev()
	if err := ValidateBoot(t); err != nil {
		m.fail(t.SandboxID, "invalid task: "+err.Error())
		return
	}
	if dev {
		if m.opts.Dev == nil {
			m.fail(t.SandboxID, devErr(DevErrNotAvailable, "dev containers are not available on this Mac").Error())
			return
		}
		if t.Size == (Size{}) {
			t.Size = devDefaultSize
		}
	} else if m.opts.ContainersOnly {
		m.fail(t.SandboxID, devErr(DevErrNotAvailable, "this host runs dev containers only").Error())
		return
	} else if err := ValidateImage(t.Image, HostArch()); err != nil {
		m.fail(t.SandboxID, err.Error())
		return
	}
	if t.IsPersistent() {
		t.ExpiresAt = nil // persistent sandboxes never expire
	}
	if t.ExpiresAt != nil && !t.ExpiresAt.After(m.opts.Now()) {
		m.fail(t.SandboxID, "task already expired")
		return
	}
	reset := t.Kind == KindReset
	// Host facts are gathered before taking the lock: they run subprocesses.
	facts, ferr := m.opts.Host.Facts(ctx, m.opts.DataDir)

	m.mu.Lock()
	if m.inflight[t.TaskID] {
		m.mu.Unlock()
		return
	}
	rec := m.boxes[t.SandboxID]
	switch {
	case reset && (rec == nil || rec.busy || rec.State == StateStopping || rec.State == StateDeleted):
		m.mu.Unlock()
		return
	case !reset && rec != nil && rec.State != StateDeleted:
		m.mu.Unlock()
		return // create is idempotent: already known
	}
	usage := m.usageLocked()
	if reset && rec.State.Active() {
		// A reset reuses the sandbox's own slot.
		usage.Count--
		usage.CPUs -= rec.Size.CPUs
		usage.MemoryMB -= rec.Size.MemoryMB
	}
	var admit error
	if ferr != nil {
		admit = refuse(RefusePowerUnknown, "cannot read host facts: %v", ferr)
	} else {
		admit = AdmitCaps(m.caps, facts, usage, t.Size)
	}
	if admit != nil {
		m.mu.Unlock()
		m.fail(t.SandboxID, admit.Error())
		return
	}
	if rec == nil || !reset {
		rec = &record{ID: t.SandboxID}
		m.boxes[t.SandboxID] = rec
	}
	rec.Size, rec.Hostname, rec.ExpiresAt = t.Size, t.Hostname, t.ExpiresAt
	rec.Kind, rec.Lifecycle, rec.Boot = kindOf(t), lifecycleOf(t), bootInfoFrom(t)
	rec.AwaitKey, rec.HostKey, rec.HostKeyPub, rec.DriveUnavailable = false, "", "", ""
	if dev {
		rec.Workspace = DevWorkspaceID(t.SandboxID)
	}
	rec.busy = true
	m.inflight[t.TaskID] = true
	if err := m.setStateLocked(rec, StateProvisioning); err != nil {
		rec.busy = false
		delete(m.inflight, t.TaskID)
		m.mu.Unlock()
		return
	}
	m.mu.Unlock()

	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer func() {
			m.mu.Lock()
			delete(m.inflight, t.TaskID)
			if r := m.boxes[t.SandboxID]; r != nil {
				r.busy = false
			}
			m.mu.Unlock()
		}()
		m.report(StateReport{SandboxID: t.SandboxID, State: StateProvisioning})
		if err := m.boot(m.ctx, t, reset); err != nil {
			m.opts.Logger.Warn("sandbox boot failed", "task", t, "error", err.Error())
			if t.keepData {
				m.markAwaitKey(t.SandboxID, err.Error()) // never wipe a persistent workspace
			} else {
				m.failRecord(t.SandboxID, err.Error())
			}
		}
	}()
}

// boot runs the provisioning pipeline: image -> disk clone -> seed -> start ->
// wait for the guest's first-boot report -> running -> delete seed.
func (m *Manager) boot(ctx context.Context, t Task, reset bool) error {
	if t.IsDev() {
		return m.bootDev(ctx, t, reset)
	}
	id := t.SandboxID
	progress := throttle(func(step string, pct int) { m.reportProgress(id, step, pct) })
	ctx = WithProgress(ctx, progress)
	progress(StepCheck, 2)
	if reset {
		// Stop the old VM (ordered), then drop its disk and seed.
		m.stopVM(ctx, m.handleOf(id))
		m.removeBoxFiles(id)
	}
	// Disk space: an advance check from the mirror's size, then the real one.
	if sz := m.opts.Images.RemoteSize(ctx, t.Image.URL); sz > 0 {
		if err := m.diskCheck(ctx, uint64(sz)); err != nil {
			return err
		}
	}
	base, size, err := m.opts.Images.Ensure(ctx, t.Image)
	if err != nil {
		return err
	}
	if err := m.diskCheck(ctx, uint64(size)); err != nil {
		return err
	}
	progress(StepDisk, 76)
	if err := os.MkdirAll(m.boxDir(id), 0o700); err != nil {
		return err
	}
	if err := CloneDisk(ctx, base, m.diskPath(id), t.Size.DiskGB); err != nil {
		return err
	}
	// A second NIC on the Mac's LAN when the nexal-vmnet bridge helper is installed
	// (lan.go). The seed names both NICs by MAC, so they are fixed now.
	nic := guestNICs(id, lanBridgeAvailable())
	m.mu.Lock()
	if r := m.boxes[id]; r != nil {
		r.LAN = nic.LANMAC != ""
	}
	m.mu.Unlock()
	// Stock cloud images have no VNC server; a desktop request installs one so the live screen has something to reach.
	appProfile := effectiveAppProfile(t)
	seed := SeedParams{SandboxID: id, InstanceID: fmt.Sprintf("%s-%d", id, m.opts.Now().Unix()),
		Hostname: t.Hostname, SetupKey: t.SetupKey, VNCPassword: t.VNCPassword,
		SSHPublicKeys: t.SSHPublicKeys, Desktop: t.Desktop,
		DriveWritable: driveWritable(t), SSHCAPublicKey: t.SSHCAPublicKey, DriveToken: t.DriveToken,
		Lifecycle: lifecycleOf(t), ManagementURL: t.ManagementURL, DriveURL: t.DriveURL,
		AppProfile: appProfile,
		// Stock cloud images carry no neXal runtime: the seed's first-boot script
		// pulls it from the same pinned sidecar image dev containers run.
		MeshImage: ResolveMeshImage(os.Getenv(MeshImageEnv)),
		NATMAC:    nic.NATMAC, LANMAC: nic.LANMAC}
	progress(StepSeed, 82)
	if err := WriteSeedDir(m.seedDir(id), seed); err != nil {
		return err
	}
	if err := m.opts.ISO(ctx, m.seedDir(id), m.seedISO(id)); err != nil {
		return err
	}
	// The plaintext seed directory is no longer needed once the ISO exists.
	_ = os.RemoveAll(m.seedDir(id))
	_ = os.Remove(m.consoleLog(id))

	progress(StepBoot, 88)
	h, err := m.opts.Hypervisor.Start(ctx, Spec{SandboxID: id, Hostname: t.Hostname, CPUs: t.Size.CPUs,
		MemoryMB: t.Size.MemoryMB, DiskPath: m.diskPath(id), SeedPath: m.seedISO(id),
		ConsoleLog: m.consoleLog(id), Desktop: t.Desktop, KeepAwake: false,
		MACAddress: nic.NATMAC, LanSocket: nic.Socket, LanMACAddress: nic.LANMAC})
	if err != nil {
		return err
	}
	m.mu.Lock()
	if r := m.boxes[id]; r != nil {
		r.Handle = h
		m.saveLocked()
	}
	m.mu.Unlock()

	progress(StepJoin, 93)
	fb, err := m.awaitFirstBoot(ctx, id, h)
	if err != nil {
		return err
	}
	m.mu.Lock()
	r := m.boxes[id]
	if r == nil {
		m.mu.Unlock()
		return errors.New("sandbox vanished during boot")
	}
	r.MeshIP, r.HostKey, r.HostKeyPub, r.AwaitKey = fb.MeshIP, fb.HostKeyFingerprint, fb.HostKey, false
	r.LanIP = fb.LanIP
	err = m.setStateLocked(r, StateRunning)
	m.mu.Unlock()
	if err != nil {
		return err
	}
	// First-boot report received: the secrets have done their job.
	if err := RemoveSeed(m.seedDir(id), m.seedISO(id)); err != nil {
		m.opts.Logger.Warn("seed not removed", "sandbox", id, "error", err.Error())
	}
	m.report(StateReport{SandboxID: id, State: StateRunning, MeshIP: fb.MeshIP, LanIP: fb.LanIP, HostKeyFingerprint: fb.HostKeyFingerprint, HostKey: fb.HostKey,
		AckTaskID: ackIf(t.ackRejoin, t.TaskID)})
	if effectiveAppProfile(t) != "" && effectiveAppProfile(t) != AppProfileNone {
		go m.watchAppSetup(id) // the app installs after the mesh join; follow and report it
	}
	return nil
}

// effectiveAppProfile is the profile the guest installs after joining the mesh: the image's own, or the
// desktop add-on for a plain image that was asked for a desktop.
func effectiveAppProfile(t Task) string {
	ap := t.Image.AppProfile
	if t.Desktop && (ap == "" || ap == AppProfileNone) {
		return AppProfileDesktop
	}
	return ap
}

func (m *Manager) diskCheck(ctx context.Context, imageBytes uint64) error {
	f, err := m.opts.Host.Facts(ctx, m.opts.DataDir)
	if err != nil {
		return err
	}
	m.mu.Lock()
	c := m.caps
	m.mu.Unlock()
	return CheckDisk(c, f.FreeDisk, imageBytes)
}

func (m *Manager) handleOf(id string) Handle {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r := m.boxes[id]; r != nil {
		return r.Handle
	}
	return Handle{}
}

// awaitFirstBoot tails the console log for the guest's report.
func (m *Manager) awaitFirstBoot(ctx context.Context, id string, h Handle) (FirstBoot, error) {
	m.mu.Lock()
	timeout := m.caps.FirstBootTimeout
	deadline := m.opts.Now().Add(timeout)
	if r := m.boxes[id]; r != nil {
		r.bootDeadline = deadline
	}
	m.mu.Unlock()
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	var lastConsole string
	for {
		select {
		case <-ctx.Done():
			return FirstBoot{}, ctx.Err()
		case <-t.C:
		}
		// Resume(gap) may have pushed this sandbox's deadline forward to credit
		// back time lost to the host sleeping mid-boot; re-read it each tick.
		m.mu.Lock()
		if r := m.boxes[id]; r != nil {
			deadline = r.bootDeadline
		}
		m.mu.Unlock()
		if text, err := readTail(m.consoleLog(id), 256<<10); err == nil {
			lastConsole = text
			fb, ok, failed, reason := scanFirstBoot(text)
			if ok {
				return fb, nil
			}
			if failed {
				if strings.TrimSpace(reason) == "" {
					// A report split by console interleaving can arrive with no reason: say what the
					// guest last printed instead of an empty message.
					reason = "no reason given (last console output: " + consoleSnippet(text) + ")"
				}
				return FirstBoot{}, fmt.Errorf("guest first-boot failed: %s", reason)
			}
		}
		if alive, err := m.opts.Hypervisor.Alive(ctx, h); err == nil && !alive {
			// The box files are deleted by the caller's failure cleanup: keep what
			// nexal-vmhost said (a rejected configuration, a failed start) and the
			// guest's last console lines, the only evidence of why it stopped.
			host, _ := readTail(m.consoleLog(id)+".host", 16<<10)
			return FirstBoot{}, fmt.Errorf("VM exited before first boot completed (nexal-vmhost: %s; last console output: %s)",
				consoleSnippet(host), consoleSnippet(lastConsole))
		}
		if m.opts.Now().After(deadline) {
			// The box files (including the console log) are about to be deleted by
			// the caller's failure cleanup, so fold the last thing the guest
			// printed into the error now -- it's the only diagnostic evidence
			// that survives the reap.
			return FirstBoot{}, fmt.Errorf("timed out waiting for the guest to join the network (last console output: %s)", consoleSnippet(lastConsole))
		}
	}
}

// readTail returns up to max trailing bytes of a file.
func readTail(path string, max int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	if fi.Size() > max {
		if _, err := f.Seek(fi.Size()-max, io.SeekStart); err != nil {
			return "", err
		}
	}
	b, err := io.ReadAll(io.LimitReader(f, max))
	return string(b), err
}

// consoleSnippet returns the last few non-blank lines of console output,
// trimmed to a size sane for an error message, or a placeholder when the
// guest never printed anything at all (the common "VM never got far enough
// to boot its init" case).
func consoleSnippet(text string) string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	var kept []string
	for i := len(lines) - 1; i >= 0 && len(kept) < 8; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			kept = append([]string{l}, kept...)
		}
	}
	if len(kept) == 0 {
		return "<none>"
	}
	snippet := strings.Join(kept, " | ")
	const max = 2000
	if len(snippet) > max {
		// The byte cut can land inside a multi-byte character (guest consoles
		// print localized text); drop the fragment so the error stays valid UTF-8.
		snippet = "..." + strings.ToValidUTF8(snippet[len(snippet)-max:], "")
	}
	return snippet
}

// ---- failure ----

// fail reports a refusal/failure for a sandbox that has no record (or whose
// record must stay untouched), e.g. an admission refusal.
func (m *Manager) fail(id, msg string) {
	m.opts.Logger.Info("sandbox task refused", "sandbox", id, "reason", msg)
	m.report(StateReport{SandboxID: id, State: StateFailed, Error: msg})
}

// failRecord moves an existing sandbox to failed: the VM is killed and the disk
// and seed are removed (a failed sandbox holds no resources), then the failure is
// reported. The record stays so a later delete task is acknowledged.
func (m *Manager) failRecord(id, msg string) {
	m.killVM(m.handleOf(id))
	m.removeBoxFiles(id)
	m.mu.Lock()
	if r := m.boxes[id]; r != nil {
		if CanTransition(r.State, StateFailed) {
			_ = m.setStateLocked(r, StateFailed)
		}
		r.Handle = Handle{}
	}
	m.saveLocked()
	m.mu.Unlock()
	m.report(StateReport{SandboxID: id, State: StateFailed, Error: msg})
}

// ---- teardown ----

// startTeardown claims the sandbox and runs the ordered teardown in a goroutine.
// It returns false if the sandbox is busy; unknown sandboxes are acknowledged as
// deleted (idempotent delete).
func (m *Manager) startTeardown(taskID, id string) bool {
	m.mu.Lock()
	if m.inflight[taskID] {
		m.mu.Unlock()
		return false
	}
	rec := m.boxes[id]
	if rec == nil {
		m.mu.Unlock()
		m.report(StateReport{SandboxID: id, State: StateDeleted})
		return true
	}
	if rec.busy {
		m.mu.Unlock()
		return false
	}
	if rec.State == StateDeleted && !rec.CleanupPending {
		delete(m.boxes, id)
		m.saveLocked()
		m.mu.Unlock()
		m.report(StateReport{SandboxID: id, State: StateDeleted})
		return true
	}
	rec.busy = true
	m.inflight[taskID] = true
	m.mu.Unlock()

	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer func() {
			m.mu.Lock()
			delete(m.inflight, taskID)
			if r := m.boxes[id]; r != nil {
				r.busy = false
			}
			m.mu.Unlock()
		}()
		m.teardown(id)
	}()
	return true
}

// teardown is the ordered spin-down (§8a): ACPI stop -> force stop after the
// grace period -> report -> remove disk and seed. If removal fails it is retried
// by reap, so a disk is never forgotten.
func (m *Manager) teardown(id string) {
	ctx := context.WithoutCancel(m.ctx) // teardown must finish even during shutdown
	m.mu.Lock()
	rec := m.boxes[id]
	if rec == nil {
		m.mu.Unlock()
		return
	}
	h := rec.Handle
	dev := rec.Kind == SandboxDevcontainer
	if rec.State != StateDeleted {
		if err := m.setStateLocked(rec, StateStopping); err != nil {
			m.mu.Unlock()
			m.opts.Logger.Warn("teardown refused", "sandbox", id, "error", err.Error())
			return
		}
		m.mu.Unlock()
		m.report(StateReport{SandboxID: id, State: StateStopping})
	} else {
		m.mu.Unlock()
	}

	if !dev {
		m.stopVM(ctx, h)
	} // a dev container is removed by removeBoxFilesErr below

	m.mu.Lock()
	if r := m.boxes[id]; r != nil {
		if r.State != StateDeleted {
			_ = m.setStateLocked(r, StateDeleted)
		}
		r.Handle = Handle{}
		r.CleanupPending = true
		m.saveLocked()
	}
	m.mu.Unlock()
	m.report(StateReport{SandboxID: id, State: StateDeleted})

	if err := m.removeBoxFilesErr(id); err != nil {
		m.opts.Logger.Warn("sandbox files not removed; will retry", "sandbox", id, "error", err.Error())
		return
	}
	m.mu.Lock()
	delete(m.boxes, id)
	m.saveLocked()
	m.mu.Unlock()
}

// stopVM requests an ACPI shutdown, waits StopGrace for the VM to exit, then
// force-kills it. It is safe on an empty Handle.
func (m *Manager) stopVM(ctx context.Context, h Handle) {
	if h.Label == "" {
		return
	}
	hv := m.opts.Hypervisor
	m.mu.Lock()
	grace := m.caps.StopGrace
	m.mu.Unlock()
	if err := hv.Stop(ctx, h); err != nil {
		m.opts.Logger.Info("graceful stop not delivered; forcing", "sandbox", h.SandboxID, "error", err.Error())
	} else {
		deadline := time.Now().Add(grace)
		for time.Now().Before(deadline) {
			if alive, err := hv.Alive(ctx, h); err == nil && !alive {
				_ = hv.Kill(ctx, h) // unload the launchd job and remove its files
				return
			}
			time.Sleep(time.Second)
		}
	}
	m.killVM(h)
}

func (m *Manager) killVM(h Handle) {
	if h.Label == "" {
		return
	}
	if err := m.opts.Hypervisor.Kill(context.WithoutCancel(m.ctx), h); err != nil {
		m.opts.Logger.Warn("force stop failed", "sandbox", h.SandboxID, "error", err.Error())
	}
}

func (m *Manager) removeBoxFiles(id string) {
	if err := m.removeBoxFilesErr(id); err != nil {
		m.opts.Logger.Warn("sandbox files not removed", "sandbox", id, "error", err.Error())
	}
}

func (m *Manager) removeBoxFilesErr(id string) error {
	if !ValidID(id) {
		return errors.New("invalid sandbox id")
	}
	var derr error
	if ws := m.workspaceOf(id); ws != "" && m.opts.Dev != nil {
		// container, volumes, mesh sidecar, DevPod state, secrets
		derr = m.opts.Dev.Delete(context.WithoutCancel(m.ctx), ws)
	}
	if err := os.RemoveAll(m.boxDir(id)); err != nil { // disk, seed, seed image, console log
		return err
	}
	return derr
}

func (m *Manager) workspaceOf(id string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r := m.boxes[id]; r != nil {
		return r.Workspace
	}
	return ""
}

// ---- housekeeping ----

// reap enforces expiry locally (the coordinator also sends delete tasks, but a
// runner that cannot reach it must still honour the lifetime) and retries
// cleanups that failed.
func (m *Manager) reap() {
	now := m.opts.Now()
	type job struct{ taskID, id string }
	var expire []job
	var cleanup []string
	m.mu.Lock()
	for id, r := range m.boxes {
		if r.busy {
			continue
		}
		switch {
		case r.CleanupPending:
			cleanup = append(cleanup, id)
		case (r.State == StateRunning || r.State == StatePaused) && r.Lifecycle != LifecyclePersistent &&
			r.ExpiresAt != nil && !r.ExpiresAt.After(now):
			expire = append(expire, job{"expiry-" + id, id})
		}
	}
	m.mu.Unlock()
	for _, id := range cleanup {
		if m.removeBoxFilesErr(id) == nil {
			m.mu.Lock()
			delete(m.boxes, id)
			m.saveLocked()
			m.mu.Unlock()
		}
	}
	for _, j := range expire {
		m.startTeardown(j.taskID, j.id)
	}
}

// recover adopts persisted sandboxes after a connector restart (see reconcile).
func (m *Manager) recover() {
	ctx := context.WithoutCancel(m.ctx)
	m.mu.Lock()
	ids := make([]string, 0, len(m.boxes))
	for id := range m.boxes {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	sort.Strings(ids)
	for _, id := range ids {
		m.reconcile(ctx, id, 0)
		m.resumeAppWatch(id)
	}
}

// resumeAppWatch follows an app install that was under way when the connector restarted: the watcher
// is otherwise started only at the guest's first boot, so a restart (an update, a crash) left the app
// without progress for the rest of the install. A console with no app lines, or an install already
// finished, needs nothing.
func (m *Manager) resumeAppWatch(id string) {
	m.mu.Lock()
	r := m.boxes[id]
	running := r != nil && r.State == StateRunning
	m.mu.Unlock()
	if !running {
		return
	}
	text, err := readTail(m.consoleLog(id), 256<<10)
	if err != nil {
		return
	}
	if p, ok := ParseAppProgress(text); ok && !p.Ready {
		go m.watchAppSetup(id)
	}
}
