package diagnostics

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nexal/connector/internal/agent"
	"nexal/connector/internal/config"
	"nexal/connector/internal/stun"
)

func validConfig() config.Config {
	return config.Config{Version: 1, Coordinator: "https://private-coordinator.test",
		Name: "private-owner-machine", HostID: "private-host-id", Listen: "127.0.0.1:8788", Paused: true,
		MemoryLimitBytes: 256 << 20, ReserveMemoryBytes: 1 << 30, IdleSeconds: 300}
}
func status(t *testing.T, report Report, id string) string {
	t.Helper()
	for _, check := range report.Checks {
		if check.ID == id {
			return check.Status
		}
	}
	t.Fatalf("missing check %s", id)
	return ""
}
func deps(c config.Config, telemetry agent.Telemetry) dependencies {
	return dependencies{
		load:  func(string) (config.Config, error) { return c, nil },
		probe: func(context.Context) agent.Telemetry { return telemetry },
		os:    "darwin", arch: "arm64",
	}
}
func TestDefaultDoctorDoesNotProbeOrRevealPrivateValues(t *testing.T) {
	c := validConfig()
	c.Tunnel = &config.Tunnel{TokenFile: "/private-token-path", Binary: "/private-binary", Hostname: "private-hostname"}
	d := deps(c, agent.Telemetry{})
	d.probe = func(context.Context) agent.Telemetry { t.Fatal("unexpected probe"); return agent.Telemetry{} }
	report := inspect(context.Background(), "/private-config-path", false, false, d)
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{c.Name, c.Coordinator, c.HostID, c.Listen, c.Tunnel.TokenFile, c.Tunnel.Binary, c.Tunnel.Hostname, "/private-config-path"} {
		if strings.Contains(string(encoded), private) {
			t.Fatalf("private value disclosed: %q", private)
		}
	}
	if report.ProductionReady || report.CredentialsRead || report.NetworkContacted || report.ConfigurationModified {
		t.Fatal("incorrect side effect or readiness claim")
	}
	if status(t, report, "configuration") != "pass" || status(t, report, "telemetry") != "not_checked" {
		t.Fatal("incorrect default checks")
	}
}
func TestDoctorSanitizesConfigurationFailure(t *testing.T) {
	d := deps(config.Config{}, agent.Telemetry{})
	d.load = func(string) (config.Config, error) { return config.Config{}, errors.New("private-path-and-secret") }
	d.probe = func(context.Context) agent.Telemetry { t.Fatal("probe after failure"); return agent.Telemetry{} }
	report := inspect(context.Background(), "ignored", true, false, d)
	b, _ := json.Marshal(report)
	if strings.Contains(string(b), "private-path-and-secret") || report.ResourcePolicy != nil || report.Mode != "unknown" {
		t.Fatal("configuration failure was not sanitized")
	}
	if status(t, report, "configuration") != "blocked" {
		t.Fatal("missing failure")
	}
}
func TestDoctorRevalidatesConfiguration(t *testing.T) {
	c := validConfig()
	c.MarketplaceEnabled = true
	report := inspect(context.Background(), "ignored", false, false, deps(c, agent.Telemetry{}))
	if status(t, report, "configuration") != "blocked" {
		t.Fatal("unsafe config accepted")
	}
}
func TestDoctorPlatformAndCancellationPreventProbe(t *testing.T) {
	for _, platform := range []string{"linux", "cancelled", "intel"} {
		t.Run(platform, func(t *testing.T) {
			d := deps(validConfig(), agent.Telemetry{})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			switch platform {
			case "linux":
				d.os = "linux"
			case "intel":
				d.arch = "amd64"
			default:
				cancel()
			}
			d.probe = func(context.Context) agent.Telemetry { t.Fatal("unexpected probe"); return agent.Telemetry{} }
			report := inspect(ctx, "ignored", true, false, d)
			if status(t, report, "telemetry") == "pass" {
				t.Fatal("false probe success")
			}
		})
	}
}
func TestDoctorTelemetryAndAdmissionBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		telemetry                     agent.Telemetry
		memory, idle, telemetryStatus string
	}{
		{"available", agent.Telemetry{Known: true, TotalMemoryBytes: 24 << 30, AvailableMemoryBytes: 8 << 30, IdleSeconds: 300}, "pass", "pass", "pass"},
		{"owner_active", agent.Telemetry{Known: true, TotalMemoryBytes: 24 << 30, AvailableMemoryBytes: 8 << 30, IdleSeconds: 299}, "pass", "warning", "pass"},
		{"low_free", agent.Telemetry{Known: true, TotalMemoryBytes: 24 << 30, AvailableMemoryBytes: 1 << 30, IdleSeconds: 300}, "warning", "pass", "pass"},
		{"total_too_small", agent.Telemetry{Known: true, TotalMemoryBytes: 1 << 30, AvailableMemoryBytes: 1 << 30, IdleSeconds: 300}, "blocked", "pass", "pass"},
		{"unknown", agent.Telemetry{}, "", "", "warning"},
		{"synthetic", agent.Telemetry{Known: true, Synthetic: true, TotalMemoryBytes: 24 << 30}, "", "", "warning"},
		{"impossible", agent.Telemetry{Known: true, TotalMemoryBytes: 1 << 30, AvailableMemoryBytes: 2 << 30}, "", "", "warning"},
		{"oversized", agent.Telemetry{Known: true, TotalMemoryBytes: 1 << 41}, "", "", "warning"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := deps(validConfig(), tc.telemetry)
			d.probe = func(ctx context.Context) agent.Telemetry {
				if _, ok := ctx.Deadline(); !ok {
					t.Fatal("missing probe deadline")
				}
				return tc.telemetry
			}
			report := inspect(context.Background(), "ignored", true, false, d)
			if status(t, report, "telemetry") != tc.telemetryStatus {
				t.Fatal("telemetry result mismatch")
			}
			if tc.memory != "" && (status(t, report, "memory_headroom") != tc.memory || status(t, report, "owner_idle") != tc.idle) {
				t.Fatal("admission diagnostic mismatch")
			}
			if report.ProductionReady {
				t.Fatal("diagnostic must never authorize production")
			}
		})
	}
}
func TestDoctorDevelopmentUnenrolledAndResumed(t *testing.T) {
	c := validConfig()
	c.Development, c.Paused, c.HostID = true, false, ""
	report := inspect(context.Background(), "ignored", false, false, deps(c, agent.Telemetry{}))
	if report.Mode != "development" || status(t, report, "stored_identity") != "warning" || status(t, report, "saved_pause") != "warning" {
		t.Fatal("saved state not correctly described")
	}
}
func TestInspectReadsConfigWithoutCreatingCredentialsOrChangingFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "config.json")
	if err := config.Save(path, validConfig()); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	report := Inspect(context.Background(), path, false, false)
	after, _ := os.ReadFile(path)
	files, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(files) != 1 || string(before) != string(after) {
		t.Fatal("diagnostic modified configuration or created files")
	}
	if status(t, report, "configuration") != "pass" {
		t.Fatal("config not read")
	}
}

// NAT observability, entirely offline: observeNAT is injected, exactly like the
// telemetry probe. No test in this package sends a STUN packet.
func natDeps(c config.Config, result stun.Result, err error) dependencies {
	d := deps(c, agent.Telemetry{})
	d.observeNAT = func(ctx context.Context) (stun.Result, error) {
		if _, ok := ctx.Deadline(); !ok {
			panic("the STUN observation must be deadline bounded")
		}
		return result, err
	}
	return d
}

func TestDoctorDoesNotQuerySTUNUnlessAsked(t *testing.T) {
	d := natDeps(validConfig(), stun.Result{}, nil)
	d.observeNAT = func(context.Context) (stun.Result, error) {
		t.Fatal("doctor sent a STUN query without --stun")
		return stun.Result{}, nil
	}
	report := inspect(context.Background(), "ignored", false, false, d)
	if report.NetworkContacted {
		t.Fatal("a default report must not claim network contact")
	}
	if report.NAT != nil {
		t.Fatal("no NAT block without --stun")
	}
	if status(t, report, "nat_reflexive") != "not_checked" {
		t.Fatal("the NAT check must report not_checked by default")
	}
}

func TestDoctorReportsReflexiveAddressAndMapping(t *testing.T) {
	result := stun.Result{Reachable: true,
		Reflexive:    netip.MustParseAddrPort("203.0.113.9:41234"),
		Mapping:      stun.MappingEndpointIndependent,
		MappingLabel: stun.MappingEndpointIndependent.String(),
		Summary:      stun.MappingEndpointIndependent.Summary(),
		Observations: []stun.Observation{{Server: "stun.cloudflare.com:3478"}, {Server: "turn.cloudflare.com:3478"}},
	}
	report := inspect(context.Background(), "ignored", false, true, natDeps(validConfig(), result, nil))
	if !report.NetworkContacted {
		t.Fatal("a STUN query is network contact and must be reported as such")
	}
	if report.NAT == nil || report.NAT.ReflexiveAddress != "203.0.113.9:41234" ||
		report.NAT.Mapping != "endpoint-independent" || len(report.NAT.Servers) != 2 {
		t.Fatalf("nat = %+v", report.NAT)
	}
	if status(t, report, "nat_reflexive") != "pass" || status(t, report, "nat_mapping") != "pass" {
		t.Fatal("an observed address and a comparable mapping should both pass")
	}
	// HONESTY: no check may claim a working peer-to-peer path, because none exists.
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"hole punching will work", "peer-to-peer is available", "will work"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("report promises more than was established: %q", forbidden)
		}
	}
	if !strings.Contains(string(encoded), "OBSERVABILITY ONLY") {
		t.Fatal("the report must say the observation establishes no connection")
	}
}

func TestDoctorReportsSymmetricNATAsAWarning(t *testing.T) {
	result := stun.Result{Reachable: true,
		Reflexive:    netip.MustParseAddrPort("203.0.113.9:1000"),
		Mapping:      stun.MappingEndpointDependent,
		MappingLabel: stun.MappingEndpointDependent.String(),
		Summary:      stun.MappingEndpointDependent.Summary()}
	report := inspect(context.Background(), "ignored", false, true, natDeps(validConfig(), result, nil))
	if status(t, report, "nat_mapping") != "warning" {
		t.Fatal("an endpoint-dependent mapping must warn: hole punching would fail")
	}
}

func TestDoctorReportsUnknownMappingWhenOnlyOneServerAnswered(t *testing.T) {
	result := stun.Result{Reachable: true,
		Reflexive:    netip.MustParseAddrPort("203.0.113.9:1000"),
		Mapping:      stun.MappingUnknown,
		MappingLabel: stun.MappingUnknown.String(), Summary: stun.MappingUnknown.Summary()}
	report := inspect(context.Background(), "ignored", false, true, natDeps(validConfig(), result, nil))
	if status(t, report, "nat_mapping") != "not_checked" {
		t.Fatal("one sample must not be reported as a classification")
	}
}

func TestDoctorReportsBlockedSTUN(t *testing.T) {
	result := stun.Result{Reachable: false, MappingLabel: "unknown", Summary: stun.MappingUnknown.Summary(),
		Observations: []stun.Observation{{Server: "stun.cloudflare.com:3478", Error: "i/o timeout"}}}
	report := inspect(context.Background(), "ignored", false, true, natDeps(validConfig(), result, nil))
	if status(t, report, "nat_reflexive") != "warning" || report.NAT == nil || report.NAT.Reachable {
		t.Fatalf("an unreachable STUN path must be a reported finding, not an error: %+v", report.NAT)
	}
	if report.NAT.ReflexiveAddress != "" {
		t.Fatal("no address may be reported when nothing answered")
	}
}

func TestDoctorDoesNotDiagnoseBlockedUDPWhenTheObservationWasInterrupted(t *testing.T) {
	// What stun.Client.Observe returns when Ctrl-C lands mid-query: no error,
	// nothing reachable, and the one server it got to marked as failed.
	result := stun.Result{Reachable: false, MappingLabel: "unknown", Summary: stun.MappingUnknown.Summary(),
		Observations: []stun.Observation{{Server: "stun.cloudflare.com:3478", Error: "context canceled"}}}
	message := func(report Report) string {
		for _, check := range report.Checks {
			if check.ID == "nat_reflexive" {
				return check.Message
			}
		}
		t.Fatal("missing check nat_reflexive")
		return ""
	}
	ctx, cancel := context.WithCancel(context.Background())
	d := natDeps(validConfig(), result, nil)
	d.observeNAT = func(context.Context) (stun.Result, error) {
		cancel()
		return result, nil
	}
	report := inspect(ctx, "ignored", false, true, d)
	if status(t, report, "nat_reflexive") != "warning" || !report.NetworkContacted {
		t.Fatalf("an interrupted observation is a warning on a run that did contact the network: %+v", report)
	}
	if got := message(report); strings.Contains(got, "blocked") || !strings.Contains(got, "interrupted") {
		t.Fatalf("an interrupted observation must not be read as a blocked port: %q", got)
	}
	if report.NAT == nil || report.NAT.Reachable || report.NAT.ReflexiveAddress != "" || len(report.NAT.Servers) != 1 {
		t.Fatalf("the per-server outcomes must still be reported, with no address: %+v", report.NAT)
	}
	for _, check := range report.Checks {
		if check.ID == "nat_mapping" {
			t.Fatal("no mapping check may be emitted without an observation")
		}
	}
	// The same silence on a run that was left to finish IS the blocked finding.
	finished := inspect(context.Background(), "ignored", false, true, natDeps(validConfig(), result, nil))
	if got := message(finished); !strings.Contains(got, "blocked") {
		t.Fatalf("an uninterrupted silent run must keep the blocked-UDP diagnosis: %q", got)
	}
	// An answer that arrived before the interruption is still an answer.
	answered := stun.Result{Reachable: true, Reflexive: netip.MustParseAddrPort("203.0.113.9:1000"),
		Mapping: stun.MappingUnknown, MappingLabel: stun.MappingUnknown.String(), Summary: stun.MappingUnknown.Summary()}
	ctx, cancel = context.WithCancel(context.Background())
	d.observeNAT = func(context.Context) (stun.Result, error) {
		cancel()
		return answered, nil
	}
	if report := inspect(ctx, "ignored", false, true, d); status(t, report, "nat_reflexive") != "pass" {
		t.Fatal("an address observed before the interruption must still be reported")
	}
}

func TestDoctorReportsSTUNStartFailureWithoutLeakingTheError(t *testing.T) {
	failure := errors.New("listen udp 192.168.7.7:0: bind: private-detail")
	report := inspect(context.Background(), "ignored", false, true, natDeps(validConfig(), stun.Result{}, failure))
	if status(t, report, "nat_reflexive") != "warning" {
		t.Fatal("a STUN start failure must be a warning, not a pass or an error")
	}
	if report.NAT != nil {
		t.Fatalf("no NAT conclusion may be reported when the observation never ran: %+v", report.NAT)
	}
	if !report.NetworkContacted {
		t.Fatal("--stun was requested, so the report must not claim an offline run")
	}
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "private-detail") || strings.Contains(string(raw), "192.168.7.7") {
		t.Fatalf("the underlying error text leaked into the report: %s", raw)
	}
	for _, check := range report.Checks {
		if check.ID == "nat_mapping" {
			t.Fatal("no mapping check may be emitted without an observation")
		}
	}
}

func TestDoctorReportsStaticPeerCountWithoutAddresses(t *testing.T) {
	c := validConfig()
	c.StaticPeers = []config.StaticPeer{{Endpoint: "https://10.20.0.5:8443",
		Fingerprint: "aa11223344556677889900112233445566778899001122334455667788990011",
		Label:       "studio vlan 20"}}
	report := inspect(context.Background(), "ignored", false, false, natDeps(c, stun.Result{}, nil))
	if status(t, report, "static_peers") != "pass" {
		t.Fatal("a configured static peer should be reported")
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"10.20.0.5", "studio vlan 20", "aa1122"} {
		if strings.Contains(string(encoded), private) {
			t.Fatalf("doctor leaked a configured value: %q", private)
		}
	}
	if !strings.Contains(string(encoded), "authorized only if the coordinator lists its fingerprint") {
		t.Fatal("the report must state that configuration is not authorization")
	}
}

// Inspect is the production entry point wiring the real loader; a missing config
// must be reported as blocked without leaking the path and without touching the
// network or the telemetry probe.
func TestInspectMissingConfigIsBlockedAndOffline(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "private-missing-config.json")
	report := Inspect(context.Background(), missing, false, false)
	if got := status(t, report, "configuration"); got != "blocked" {
		t.Fatalf("configuration = %s, want blocked", got)
	}
	if got := status(t, report, "telemetry"); got != "not_checked" {
		t.Fatalf("telemetry = %s, want not_checked", got)
	}
	if report.NetworkContacted {
		t.Fatal("report claims network contact for an offline run")
	}
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "private-missing-config") {
		t.Fatalf("report leaks config path: %s", raw)
	}
}

func TestInspectWithMissingConfigIsOfflineAndBlocked(t *testing.T) {
	report := Inspect(context.Background(), filepath.Join(t.TempDir(), "missing.json"), false, false)
	if report.NetworkContacted {
		t.Fatal("an Inspect run without nat must not claim network contact")
	}
	if got := status(t, report, "configuration"); got != "blocked" {
		t.Fatalf("configuration status = %q, want blocked", got)
	}
	if got := status(t, report, "telemetry"); got != "not_checked" {
		t.Fatalf("telemetry status = %q, want not_checked", got)
	}
	if report.Mode != "unknown" {
		t.Fatalf("mode = %q, want unknown", report.Mode)
	}
}

// Inspect is the production entry point wiring real dependencies. With probe and
// nat both off it must stay offline and, for a missing config file, report the
// configuration as blocked without echoing the (private) path back.
func TestInspectDefaultsStayOfflineAndDoNotEchoMissingConfigPath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private-missing-dir", "config.json")
	report := Inspect(context.Background(), path, false, false)
	if got := status(t, report, "configuration"); got != "blocked" {
		t.Fatalf("configuration = %q, want blocked", got)
	}
	if report.NetworkContacted {
		t.Fatal("report claims network contact without nat being requested")
	}
	if report.Mode != "unknown" {
		t.Fatalf("mode = %q, want unknown", report.Mode)
	}
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "private-missing-dir") {
		t.Fatalf("report leaked config path: %s", raw)
	}
}

func TestInspectPublicEntryPointStaysOfflineAndHidesPath(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "private-missing-config.json")
	report := Inspect(context.Background(), missing, false, false)
	if report.NetworkContacted {
		t.Fatal("default Inspect must not contact the network")
	}
	if got := status(t, report, "configuration"); got != "blocked" {
		t.Fatalf("configuration status = %q, want blocked", got)
	}
	if got := status(t, report, "telemetry"); got != "not_checked" {
		t.Fatalf("telemetry status = %q, want not_checked", got)
	}
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "private-missing-config") {
		t.Fatal("report leaked the configuration path")
	}
}

// The exported entry point must stay offline and must not echo the config path
// when the file is missing and neither --probe nor --nat was requested.
func TestInspectPublicEntryPointMissingConfigStaysOfflineAndHidesPath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private-missing-config.json")
	report := Inspect(context.Background(), path, false, false)
	if got := status(t, report, "configuration"); got != "blocked" {
		t.Fatalf("configuration = %q, want blocked", got)
	}
	if report.NetworkContacted {
		t.Fatal("offline inspection claimed network contact")
	}
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "private-missing-config") {
		t.Fatalf("report leaked config path: %s", raw)
	}
}

// Inspect is the production entry point; every other test goes through inspect
// with injected dependencies. With probe and nat both off it must stay offline
// and report a missing configuration as blocked without leaking the path.
func TestInspectPublicEntryPointOfflineWithMissingConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private-missing-dir", "config.json")
	report := Inspect(context.Background(), path, false, false)
	if report.NetworkContacted {
		t.Fatal("Inspect without nat must not claim network contact")
	}
	if got := status(t, report, "configuration"); got != "blocked" {
		t.Fatalf("configuration status = %q, want blocked", got)
	}
	if got := status(t, report, "telemetry"); got != "not_checked" {
		t.Fatalf("telemetry status = %q, want not_checked", got)
	}
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "private-missing-dir") {
		t.Fatal("report leaked the configuration path")
	}
}

func TestInspectWithRealDependenciesStaysOfflineAndBlocksMissingConfig(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "absent.json")
	report := Inspect(context.Background(), missing, false, false)
	if got := status(t, report, "configuration"); got != "blocked" {
		t.Fatalf("configuration = %q, want blocked", got)
	}
	if got := status(t, report, "telemetry"); got != "not_checked" {
		t.Fatalf("telemetry = %q, want not_checked without --probe", got)
	}
	if report.NetworkContacted || report.CredentialsRead || report.ConfigurationModified || report.ProductionReady || report.NAT != nil {
		t.Fatalf("offline inspect made claims it must not: %+v", report)
	}
	if _, err := os.Stat(missing); err == nil {
		t.Fatal("Inspect created the config file")
	}
}

func TestDoctorTreatsTelemetryFromAnExpiredProbeAsUntrustworthy(t *testing.T) {
	good := agent.Telemetry{Known: true, TotalMemoryBytes: 24 << 30, AvailableMemoryBytes: 8 << 30, IdleSeconds: 300}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d := deps(validConfig(), good)
	// The probe returns plausible readings but only after its deadline context
	// is done; those readings must not be trusted.
	d.probe = func(context.Context) agent.Telemetry {
		cancel()
		return good
	}
	report := inspect(ctx, "ignored", true, false, d)
	if status(t, report, "telemetry") != "warning" {
		t.Fatal("telemetry from an expired probe must be a warning")
	}
	for _, c := range report.Checks {
		if c.ID == "memory_headroom" || c.ID == "owner_idle" {
			t.Fatalf("admission check %s must not be emitted from expired telemetry", c.ID)
		}
	}
}

func TestDoctorRejectsTelemetryBelowMinimumMemory(t *testing.T) {
	tiny := agent.Telemetry{Known: true, TotalMemoryBytes: 256<<20 - 1, AvailableMemoryBytes: 128 << 20, IdleSeconds: 300}
	report := inspect(context.Background(), "ignored", true, false, deps(validConfig(), tiny))
	if status(t, report, "telemetry") != "warning" {
		t.Fatal("total memory below 256 MiB must not be trusted")
	}
}

// Inspect is the production wiring around inspect: with a missing config file
// and neither --probe nor --stun it must stay offline, report the configuration
// as blocked, and never echo the (private) path it was given.
func TestInspectMissingConfigIsBlockedOfflineAndDoesNotLeakPath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private-missing-dir", "config.json")
	report := Inspect(context.Background(), path, false, false)
	if got := status(t, report, "configuration"); got != "blocked" {
		t.Fatalf("configuration = %q, want blocked", got)
	}
	if report.NetworkContacted || report.CredentialsRead || report.ConfigurationModified || report.ProductionReady {
		t.Fatalf("unexpected side-effect flags: %+v", report)
	}
	if report.Mode != "unknown" || report.NAT != nil || report.ResourcePolicy != nil {
		t.Fatalf("mode/nat/policy = %q/%v/%v", report.Mode, report.NAT, report.ResourcePolicy)
	}
	out, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "private-missing-dir") {
		t.Fatalf("report leaked the config path: %s", out)
	}
}
