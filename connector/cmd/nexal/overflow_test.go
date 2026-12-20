package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nexal/connector/internal/config"
)

type memSecrets map[string]string

func (m memSecrets) Get(_ context.Context, n string) (string, error) {
	if v, ok := m[n]; ok {
		return v, nil
	}
	return "", errors.New("none")
}
func (m memSecrets) Put(_ context.Context, n, v string) error { m[n] = v; return nil }
func (m memSecrets) Delete(_ context.Context, n string) error { delete(m, n); return nil }

func TestBuildOverflow(t *testing.T) {
	ctx := context.Background()
	gpu := &config.OverflowTier{Name: "gpu", BaseURL: "https://api.runpod.ai/v2/x/openai/v1", Model: "m", FirstByteSeconds: 30}
	on := config.Config{Overflow: &config.OverflowConfig{Enabled: true, GPU: gpu, GPUPeers: []string{"10.0.0.2"}, MaxWaitSeconds: 60, DailyLimit: 5}}
	if buildOverflow(ctx, config.Config{}, memSecrets{}) != nil {
		t.Fatal("absent config must be off")
	}
	if buildOverflow(ctx, on, memSecrets{}) != nil {
		t.Fatal("a tier without a key must not be used")
	}
	ov := buildOverflow(ctx, on, memSecrets{"overflow-gpu": "0123456789abcdef"})
	if ov == nil || ov.GPU == nil || ov.Cloud != nil || !ov.GPUPeers["10.0.0.2"] || ov.GPUPeers["10.0.0.3"] || ov.DailyLimit != 5 {
		t.Fatalf("%+v", ov)
	}
	on.Overflow.Enabled = false
	off := buildOverflow(ctx, on, memSecrets{"overflow-gpu": "0123456789abcdef"})
	if off == nil || off.Enabled {
		t.Fatal("disabled keeps the tier ready but does not offload")
	}
	if tiers, _, _ := off.Plan("10.0.0.2", "m", 1<<20, 0); len(tiers) != 0 {
		t.Fatal("disabled must not offload")
	}
}

// A peer entry is compared with the host part of RemoteAddr, so every spelling the settings accept has to be
// stored in the form Go prints an address in.
func TestBuildOverflowMatchesPeersHoweverTheyAreSpelled(t *testing.T) {
	gpu := &config.OverflowTier{Name: "gpu", BaseURL: "https://api.runpod.ai/v2/x/openai/v1", Model: "m"}
	c := config.Config{Overflow: &config.OverflowConfig{Enabled: true, Always: true, GPU: gpu,
		GPUPeers: []string{"FD7A:115C:A1E0::2", "fd7a:115c:a1e0:0:0:0:0:3", "::ffff:100.64.0.2", "100.64.0.4"}}}
	if err := c.Overflow.Validate(); err != nil {
		t.Fatalf("the settings refuse these spellings, so the test no longer covers anything: %v", err)
	}
	ov := buildOverflow(context.Background(), c, memSecrets{"overflow-gpu": "0123456789abcdef"})
	if ov == nil {
		t.Fatal("no router built")
	}
	for _, remote := range []string{"[fd7a:115c:a1e0::2]:50000", "[fd7a:115c:a1e0::3]:50000", "100.64.0.2:50000", "100.64.0.4:50000"} {
		peer, _, err := net.SplitHostPort(remote)
		if err != nil {
			t.Fatal(err)
		}
		if tiers, _, _ := ov.Plan(peer, "m", 1, 0); len(tiers) != 1 {
			t.Errorf("listed peer %s was not offered the GPU tier", peer)
		}
	}
	if tiers, _, _ := ov.Plan("100.64.0.9", "m", 1, 0); len(tiers) != 0 {
		t.Error("an unlisted peer was offered the GPU tier")
	}
	if all := buildOverflow(context.Background(), config.Config{Overflow: &config.OverflowConfig{Enabled: true, Always: true, GPU: gpu,
		GPUPeers: []string{"*"}}}, memSecrets{"overflow-gpu": "0123456789abcdef"}); all == nil || !all.GPUPeers["*"] {
		t.Error("the wildcard entry was not kept as written")
	}
}

func TestOverflowStatusNeverCarriesKeys(t *testing.T) {
	st := overflowStatus(context.Background(), config.Config{}, memSecrets{"overflow-gpu": "SECRETSECRETSECRET"})
	if st["gpuKeyStored"] != true || st["cloudKeyStored"] != false {
		t.Fatal(st)
	}
	if b, _ := json.Marshal(st); strings.Contains(string(b), "SECRETSECRET") {
		t.Fatal("key leaked into status")
	}
}

func TestSplitListTrimsAndDropsEmpties(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"", nil},
		{" , ,", nil},
		{"a", []string{"a"}},
		{" a , b,,c ", []string{"a", "b", "c"}},
	}
	for _, c := range cases {
		got := splitList(c.in)
		if len(got) != len(c.want) {
			t.Fatalf("splitList(%q) = %q, want %q", c.in, got, c.want)
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Fatalf("splitList(%q) = %q, want %q", c.in, got, c.want)
			}
		}
	}
}

func TestOverflowCommandRejectsBadInvocationBeforeTouchingConfig(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := t.TempDir() + "/missing.json"
	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"no action", nil, "usage: nexal overflow"},
		{"unknown flag", []string{"status", "--config", cfg, "--bogus"}, "invalid command flags"},
		{"positional argument", []string{"status", "--config", cfg, "extra"}, "unexpected positional arguments"},
	} {
		err := overflowCommand(context.Background(), c.args)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want containing %q", c.name, err, c.want)
		}
	}
}

func TestOverflowKeyActionsRequireAKnownTier(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	secretsDir := t.TempDir()
	if err := os.Chmod(secretsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NEXAL_SECRETS_DIR", secretsDir)
	path := t.TempDir() + "/private/config.json"
	c := config.Config{
		Version: 1, Coordinator: "http://127.0.0.1:1", Name: "M2 mini", Listen: "127.0.0.1:8788",
		Development: true, Paused: true, MemoryLimitBytes: 256 << 20,
		ReserveMemoryBytes: 4096 << 20, IdleSeconds: 300,
	}
	if err := config.Save(path, c); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"set-key", "--config", path},
		{"set-key", "--tier", "bogus", "--config", path},
		{"clear-key", "--tier", "GPU", "--config", path},
	} {
		err := overflowCommand(context.Background(), args)
		if err == nil || !strings.Contains(err.Error(), "--tier gpu|cloud|hf") {
			t.Errorf("%v: err = %v, want tier usage error", args, err)
		}
	}
}

func TestOverflowUnknownActionIsRefused(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	secretsDir := t.TempDir()
	if err := os.Chmod(secretsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NEXAL_SECRETS_DIR", secretsDir)
	path := t.TempDir() + "/private/config.json"
	c := config.Config{
		Version: 1, Coordinator: "http://127.0.0.1:1", Name: "M2 mini", Listen: "127.0.0.1:8788",
		Development: true, Paused: true, MemoryLimitBytes: 256 << 20,
		ReserveMemoryBytes: 4096 << 20, IdleSeconds: 300,
	}
	if err := config.Save(path, c); err != nil {
		t.Fatal(err)
	}
	err := overflowCommand(context.Background(), []string{"frobnicate", "--config", path})
	if err == nil || !strings.Contains(err.Error(), "unknown overflow action") {
		t.Fatalf("err = %v, want unknown overflow action", err)
	}
}

// `overflow set` only changes the flags that were given, defaults a tier's name to its kind, and removes a
// tier on --remove-gpu; a second call must keep what the first one saved.
func TestOverflowSetPersistsAndMergesOnlyGivenFlags(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	secretsDir := t.TempDir()
	if err := os.Chmod(secretsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NEXAL_SECRETS_DIR", secretsDir)
	path := t.TempDir() + "/private/config.json"
	c := config.Config{
		Version: 1, Coordinator: "http://127.0.0.1:1", Name: "M2 mini", Listen: "127.0.0.1:8788",
		Development: true, Paused: true, MemoryLimitBytes: 256 << 20,
		ReserveMemoryBytes: 4096 << 20, IdleSeconds: 300,
	}
	if err := config.Save(path, c); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := overflowCommand(ctx, []string{"set", "--config", path, "--enabled=true", "--daily-limit", "5",
		"--gpu-url", "https://example.com/v1", "--gpu-model", "m", "--gpu-peers", " 100.64.0.2 , ,100.64.0.3"}); err != nil {
		t.Fatalf("first set: %v", err)
	}
	got, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	o := got.Overflow
	if o == nil || !o.Enabled || o.DailyLimit != 5 || o.GPU == nil || o.GPU.Name != "gpu" || o.GPU.Model != "m" ||
		len(o.GPUPeers) != 2 || o.GPUPeers[0] != "100.64.0.2" || o.GPUPeers[1] != "100.64.0.3" || o.Cloud != nil {
		t.Fatalf("after first set: %+v", o)
	}
	if err := overflowCommand(ctx, []string{"set", "--config", path, "--gpu-model", "m2"}); err != nil {
		t.Fatalf("second set: %v", err)
	}
	got, _ = config.Load(path)
	o = got.Overflow
	if !o.Enabled || o.DailyLimit != 5 || o.GPU.Model != "m2" || o.GPU.BaseURL != "https://example.com/v1" {
		t.Fatalf("second set lost earlier settings: %+v", o)
	}
	if err := overflowCommand(ctx, []string{"set", "--config", path, "--remove-gpu"}); err == nil || !strings.Contains(err.Error(), "needs a gpu or cloud tier") {
		t.Fatalf("removing the only tier while enabled: err = %v", err)
	}
	if err := overflowCommand(ctx, []string{"set", "--config", path, "--remove-gpu", "--enabled=false"}); err != nil {
		t.Fatalf("remove: %v", err)
	}
	got, _ = config.Load(path)
	if got.Overflow.GPU != nil || got.Overflow.Enabled {
		t.Fatalf("remove-gpu: %+v", got.Overflow)
	}
}

// Every action except status takes the configuration lock, and taking it stops a running agent. A mistyped
// action or tier must be refused before that, so it can never disconnect the Mac only to fail with a usage error.
// The lock is held here: an invocation that reached it would report the lock instead of the usage error.
func TestOverflowBadActionOrTierIsRefusedBeforeTakingTheLock(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // no machine lock file: nothing is registered as a running agent
	path := filepath.Join(t.TempDir(), "config.json")
	held, err := config.Lock(path)
	if err != nil {
		t.Fatal(err)
	}
	defer held()
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"frobnicate", "--config", path}, "unknown overflow action"},
		{[]string{"set-key", "--config", path}, "--tier gpu|cloud|hf"},
		{[]string{"clear-key", "--tier", "bogus", "--config", path}, "--tier gpu|cloud|hf"},
	} {
		err := overflowCommand(context.Background(), c.args)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: err = %v, want containing %q", c.args, err, c.want)
		}
	}
}
