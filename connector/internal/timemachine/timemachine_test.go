package timemachine

import (
	"runtime"
	"strings"
	"testing"
	"time"
)

func validConfig() Config {
	return Config{Enabled: true, Entitled: true, Revision: 1, ShareName: "NexalBackup", MountPath: "/mnt/nexal-backup", Backend: BackendJuiceFS, QuotaBytes: 500 << 30, MeshCIDRs: []string{"100.64.0.0/10", "10.20.0.0/16"}, Advertise: true}
}

func TestShortLivedCredentialIsValidatedAndAlwaysRedacted(t *testing.T) {
	now := time.Now()
	c := Credentials{AccessKeyID: "access", SecretAccessKey: "secret", SessionToken: "session", Bucket: "bucket", Prefix: "tenants/t/time-machine/n/", Permission: "object-read-write", Endpoint: "https://account.example.test", ExpiresAt: now.Add(time.Hour).UTC().Format(time.RFC3339Nano), TTLSeconds: 3600, MaxTTLSeconds: 3600, WritesAreAccounted: false}
	if err := c.Validate(now); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(c.String(), c.SecretAccessKey) {
		t.Fatal("formatted credential disclosed secret")
	}
	c.Zero()
	if c.AccessKeyID != "" || c.SecretAccessKey != "" || c.SessionToken != "" {
		t.Fatal("credential was not cleared")
	}
	c = Credentials{AccessKeyID: "a", SecretAccessKey: "s", SessionToken: "t", Bucket: "b", Prefix: "p", Permission: "object-read-write", Endpoint: "http://plain.test", ExpiresAt: now.Add(time.Hour).Format(time.RFC3339Nano), TTLSeconds: 3600, MaxTTLSeconds: 3600}
	if c.Validate(now) == nil {
		t.Fatal("plaintext credential endpoint accepted")
	}
}

func TestDisabledIsClosedAndNeedsNoConfig(t *testing.T) {
	c := Config{}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := Evaluate(c, Observation{}); got.State != "disabled" || got.Advertised {
		t.Fatalf("%+v", got)
	}
}

func TestValidationRejectsEntitlementSecretsAndPublicNetworks(t *testing.T) {
	for name, mutate := range map[string]func(*Config){
		"not entitled": func(c *Config) { c.Entitled = false }, "root": func(c *Config) { c.MountPath = "/" },
		"too small": func(c *Config) { c.QuotaBytes = 1 }, "public cidr": func(c *Config) { c.MeshCIDRs = []string{"8.8.8.0/24"} },
		"noncanonical cidr": func(c *Config) { c.MeshCIDRs = []string{"10.0.0.1/8"} }, "unsafe name": func(c *Config) { c.ShareName = "x]\nguest ok = yes" },
	} {
		t.Run(name, func(t *testing.T) {
			c := validConfig()
			mutate(&c)
			if c.Validate() == nil {
				t.Fatal("unsafe config accepted")
			}
		})
	}
}

func TestStatusRequiresObservedBackendSMBAndAdvertisement(t *testing.T) {
	c := validConfig()
	o := Observation{Platform: "linux", AdminAvailable: true, FreeBytes: 600 << 30}
	if got := Evaluate(c, o); got.DetailCode != "juicefs_mount_required" {
		t.Fatalf("%+v", got)
	}
	o.BackendMounted = true
	o.BackendType = BackendJuiceFS
	if got := Evaluate(c, o); got.DetailCode != "smb_configuration_pending" {
		t.Fatalf("%+v", got)
	}
	o.SMBConfigured = true
	o.SMBHealthy = true
	if got := Evaluate(c, o); got.DetailCode != "bonjour_advertisement_missing" {
		t.Fatalf("%+v", got)
	}
	o.Advertised = true
	if got := Evaluate(c, o); got.State != "ready" {
		t.Fatalf("%+v", got)
	}
}

func TestSambaStanzaIsFruitCapableQuotaBoundAndMeshOnly(t *testing.T) {
	b, err := RenderSambaShare(validConfig())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"vfs objects = catia fruit streams_xattr", "fruit:time machine = yes", "fruit:time machine max size = 536870912000", "smb encrypt = required", "server signing = mandatory", "hosts allow = 100.64.0.0/10 10.20.0.0/16", "hosts deny = 0.0.0.0/0 ::/0", "guest ok = no"} {
		if !strings.Contains(b, want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestSambaStanzaRefusesDisabledOrInvalidConfig(t *testing.T) {
	disabled := validConfig()
	disabled.Enabled = false
	if b, err := RenderSambaShare(disabled); err == nil || b != "" {
		t.Fatalf("disabled config rendered a share: %q, %v", b, err)
	}
	invalid := validConfig()
	invalid.MeshCIDRs = []string{"8.8.8.0/24"}
	if b, err := RenderSambaShare(invalid); err == nil || b != "" {
		t.Fatalf("public mesh CIDR rendered a share: %q, %v", b, err)
	}
}

func TestDeployedCoordinatorShapeAcceptsDefaultShareAndRejectsTraversal(t *testing.T) {
	w := CoordinatorConfig{Enabled: true, NetworkID: "23027787-ec10-462d-aeac-c87ac011f7da", Protocol: "smb", Port: 445, QuotaBytes: 100 << 30, RefreshAfterSeconds: 60}
	w.Bonjour.ServiceType = "_adisk._tcp"
	w.Bonjour.ShareName = "neXal Time Machine"
	w.Storage.Driver = "juicefs"
	w.Storage.Backend = "r2"
	w.Storage.ObjectPrefix = "tenants/t/time-machine/n/"
	w.Storage.CredentialEndpoint = "/api/v2/devices/h/time-machine/credentials"
	local, err := w.Local()
	if err != nil {
		t.Fatalf("deployed shape rejected: %v", err)
	}
	if local.Advertise {
		t.Fatal("ordinary backup configuration silently enabled recovery advertisement")
	}
	w.NetworkID = "../../private"
	if _, err := w.Local(); err == nil {
		t.Fatal("path traversal network id accepted")
	}
}

func TestDisabledCoordinatorConfigIsZeroWithoutValidation(t *testing.T) {
	// A disabled coordinator payload is the normal "not entitled" answer and carries
	// none of the required fields; it must yield an empty, disabled local config
	// rather than an "invalid configuration" error.
	local, err := CoordinatorConfig{Enabled: false, NetworkID: "../../private", Port: 22}.Local()
	if err != nil {
		t.Fatalf("disabled coordinator config rejected: %v", err)
	}
	if local.Enabled || local.Advertise || local.MountPath != "" || len(local.MeshCIDRs) != 0 {
		t.Fatalf("disabled coordinator config produced a non-zero local config: %+v", local)
	}
}

func TestUsageValidate(t *testing.T) {
	now := time.Now().UTC()
	ok := Usage{SampleID: "sample-0001", ObservedAt: now.Format(time.RFC3339Nano)}
	if err := ok.Validate(); err != nil {
		t.Fatalf("valid usage rejected: %v", err)
	}
	bad := map[string]Usage{
		"short id":    {SampleID: "short", ObservedAt: ok.ObservedAt},
		"long id":     {SampleID: strings.Repeat("a", 121), ObservedAt: ok.ObservedAt},
		"whitespace":  {SampleID: "sample 0001", ObservedAt: ok.ObservedAt},
		"bad time":    {SampleID: ok.SampleID, ObservedAt: "yesterday"},
		"future time": {SampleID: ok.SampleID, ObservedAt: now.Add(time.Hour).Format(time.RFC3339Nano)},
	}
	for name, u := range bad {
		if u.Validate() == nil {
			t.Errorf("%s: expected rejection", name)
		}
	}
}

func TestCoordinatorStateMapsStatus(t *testing.T) {
	cases := []struct {
		in            Status
		state, detail string
	}{
		{Status{State: "disabled", DetailCode: "ignored"}, "disabled", ""},
		{Status{State: "ready"}, "advertising", ""},
		{Status{State: "configuring", DetailCode: "mount_pending"}, "pending", "mount_pending"},
		{Status{State: "action_required", DetailCode: "grant_access"}, "pending", "grant_access"},
		{Status{State: "degraded", DetailCode: "smb_down"}, "error", "smb_down"},
		{Status{State: "degraded"}, "error", "time_machine_unavailable"},
	}
	for _, c := range cases {
		state, detail := CoordinatorState(c.in)
		if state != c.state || detail != c.detail {
			t.Errorf("%+v: got (%q,%q), want (%q,%q)", c.in, state, detail, c.state, c.detail)
		}
	}
}

func TestFirstPrefersTheValueAndFallsBackOnlyWhenEmpty(t *testing.T) {
	if got := first("observed", "fallback"); got != "observed" {
		t.Errorf("first(non-empty) = %q, want observed", got)
	}
	if got := first("", "fallback"); got != "fallback" {
		t.Errorf("first(empty) = %q, want fallback", got)
	}
}

func TestPlatformReportsTheRuntimeOS(t *testing.T) {
	if got := Platform(); got != runtime.GOOS {
		t.Errorf("Platform() = %q, want %q", got, runtime.GOOS)
	}
}

func TestEvaluateBlockedAndDegradedBranches(t *testing.T) {
	ready := Observation{Platform: "linux", BackendMounted: true, BackendType: BackendJuiceFS, FreeBytes: 600 << 30,
		AdminAvailable: true, SMBConfigured: true, SMBHealthy: true, Advertised: true}
	for name, tc := range map[string]struct {
		cfg    func(*Config)
		obs    func(*Observation)
		state  string
		detail string
	}{
		"not entitled":        {func(c *Config) { c.Entitled = false }, nil, "blocked", "paid_entitlement_required"},
		"invalid config":      {func(c *Config) { c.MountPath = "/" }, nil, "blocked", "invalid_coordinator_config"},
		"unsupported os":      {nil, func(o *Observation) { o.Platform = "windows" }, "unsupported", "unsupported_platform"},
		"wrong backend type":  {nil, func(o *Observation) { o.BackendType = "nfs" }, "blocked", "juicefs_mount_required"},
		"insufficient space":  {nil, func(o *Observation) { o.FreeBytes = MinQuotaBytes - 1 }, "blocked", "insufficient_backend_space"},
		"admin unavailable":   {nil, func(o *Observation) { o.AdminAvailable = false }, "action_required", "administrator_approval_required"},
		"smb unhealthy":       {nil, func(o *Observation) { o.SMBHealthy = false }, "degraded", "smb_health_check_failed"},
		"smb unhealthy coded": {nil, func(o *Observation) { o.SMBHealthy = false; o.LastErrorCode = "smb_auth" }, "degraded", "smb_auth"},
	} {
		t.Run(name, func(t *testing.T) {
			c, o := validConfig(), ready
			if tc.cfg != nil {
				tc.cfg(&c)
			}
			if tc.obs != nil {
				tc.obs(&o)
			}
			if got := Evaluate(c, o); got.State != tc.state || got.DetailCode != tc.detail {
				t.Fatalf("got %+v, want state=%s detail=%s", got, tc.state, tc.detail)
			}
		})
	}
}

func TestConfigValidateRejectsStructuralFaults(t *testing.T) {
	many := make([]string, 17)
	for i := range many {
		many[i] = "10.0.0.0/8"
	}
	for name, mutate := range map[string]func(*Config){
		"zero revision":    func(c *Config) { c.Revision = 0 },
		"wrong backend":    func(c *Config) { c.Backend = "local" },
		"relative mount":   func(c *Config) { c.MountPath = "mnt/backup" },
		"unclean mount":    func(c *Config) { c.MountPath = "/mnt/../etc" },
		"no cidrs":         func(c *Config) { c.MeshCIDRs = nil },
		"too many cidrs":   func(c *Config) { c.MeshCIDRs = many },
		"unparseable cidr": func(c *Config) { c.MeshCIDRs = []string{"not-a-cidr"} },
		"empty name":       func(c *Config) { c.ShareName = "" },
		"leading dash":     func(c *Config) { c.ShareName = "-x" },
		"padded name":      func(c *Config) { c.ShareName = " x" },
		"long name":        func(c *Config) { c.ShareName = strings.Repeat("a", 65) },
	} {
		t.Run(name, func(t *testing.T) {
			c := validConfig()
			mutate(&c)
			if c.Validate() == nil {
				t.Fatal("invalid config accepted")
			}
		})
	}
}

func TestCredentialsValidateRejectsFaults(t *testing.T) {
	now := time.Now()
	good := func() Credentials {
		return Credentials{AccessKeyID: "a", SecretAccessKey: "s", SessionToken: "t", Bucket: "b", Prefix: "p", Permission: "object-read-write", Endpoint: "https://x.test", ExpiresAt: now.Add(time.Hour).UTC().Format(time.RFC3339Nano), TTLSeconds: 3600, MaxTTLSeconds: 3600}
	}
	for name, mutate := range map[string]func(*Credentials){
		"bad expiry":        func(c *Credentials) { c.ExpiresAt = "soon" },
		"expiring soon":     func(c *Credentials) { c.ExpiresAt = now.Add(10 * time.Second).UTC().Format(time.RFC3339Nano) },
		"too far":           func(c *Credentials) { c.ExpiresAt = now.Add(2 * time.Hour).UTC().Format(time.RFC3339Nano) },
		"zero ttl":          func(c *Credentials) { c.TTLSeconds = 0 },
		"long ttl":          func(c *Credentials) { c.TTLSeconds = 3601 },
		"long max ttl":      func(c *Credentials) { c.MaxTTLSeconds = 3601 },
		"wrong permission":  func(c *Credentials) { c.Permission = "admin" },
		"accounted writes":  func(c *Credentials) { c.WritesAreAccounted = true },
		"no access key":     func(c *Credentials) { c.AccessKeyID = "" },
		"no secret":         func(c *Credentials) { c.SecretAccessKey = "" },
		"no session":        func(c *Credentials) { c.SessionToken = "" },
		"no bucket":         func(c *Credentials) { c.Bucket = "" },
		"no prefix":         func(c *Credentials) { c.Prefix = "" },
		"space in endpoint": func(c *Credentials) { c.Endpoint = "https://x.test/a b" },
	} {
		t.Run(name, func(t *testing.T) {
			c := good()
			mutate(&c)
			if c.Validate(now) == nil {
				t.Fatal("invalid credential accepted")
			}
		})
	}
	g := good()
	if err := g.Validate(now); err != nil {
		t.Fatalf("baseline rejected: %v", err)
	}
}
