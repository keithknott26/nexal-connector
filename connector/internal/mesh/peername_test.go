package mesh

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func TestPeerNameSerialThenHostname(t *testing.T) {
	cases := map[[2]string]string{
		{"c02xk1abcd12", "Keiths-Mac-mini"}:     "C02XK1ABCD12-Keiths-Mac-mini",
		{"C02XK1ABCD12", "Keith’s MacBook Pro"}: "C02XK1ABCD12-Keith-s-MacBook-Pro",
		{"", "Keiths-MacBook-Pro"}:              "Keiths-MacBook-Pro",
		{"C02XK1ABCD12", ""}:                    "C02XK1ABCD12",
		{" ", "--"}:                             "",
	}
	for in, want := range cases {
		if got := PeerName(in[0], in[1]); got != want {
			t.Errorf("PeerName(%q, %q) = %q, want %q", in[0], in[1], got, want)
		}
	}
	long := PeerName("C02XK1ABCD12", strings.Repeat("a", 80))
	if len(long) > maxPeerNameLength || strings.HasSuffix(long, "-") {
		t.Fatalf("not a DNS label: %q", long)
	}
}

func TestPlatformSerial(t *testing.T) {
	out := []byte("+-o J416sAP  <class IOPlatformExpertDevice>\n    \"IOPlatformUUID\" = \"X\"\n    \"IOPlatformSerialNumber\" = \"C02XK1ABCD12\"\n")
	if got := platformSerial(out); got != "C02XK1ABCD12" {
		t.Fatalf("got %q", got)
	}
	if got := platformSerial([]byte("nothing")); got != "" {
		t.Fatalf("got %q", got)
	}
	// A line naming the key without a value must yield nothing, and must not fall through to a later line.
	malformed := []byte("    \"IOPlatformSerialNumber\"\n    \"IOPlatformSerialNumber\" = \"C02XK1ABCD12\"\n")
	if got := platformSerial(malformed); got != "" {
		t.Fatalf("malformed line: got %q", got)
	}
}

func TestStartupSetsHostnameOnlyWhenKnown(t *testing.T) {
	plan := StartupPlan{SetupKey: "secret", ManagementURL: "https://management.example"}
	args, err := plan.Arguments("/private/tmp/credential")
	if err != nil || slices.Contains(args, "--hostname") {
		t.Fatalf("unexpected hostname flag: %v %v", args, err)
	}
	plan.Hostname = "C02XK1ABCD12-Keiths-Mac-mini"
	args, err = plan.Arguments("/private/tmp/credential")
	if err != nil {
		t.Fatal(err)
	}
	i := slices.Index(args, "--hostname")
	if i < 0 || i+1 >= len(args) || args[i+1] != plan.Hostname {
		t.Fatalf("missing hostname: %v", args)
	}
}

// LocalPeerName shells out to macOS tools; wherever they are missing it must
// degrade to the OS hostname instead of failing, and always return a name that
// is a single valid DNS label.
func TestLocalPeerNameIsAValidLabel(t *testing.T) {
	name := LocalPeerName(context.Background())
	if len(name) > maxPeerNameLength {
		t.Fatalf("LocalPeerName() = %q, longer than %d", name, maxPeerNameLength)
	}
	if name != sanitizeLabel(name) {
		t.Fatalf("LocalPeerName() = %q, not a sanitized label", name)
	}
}

// The 63-byte DNS label limit is inclusive, and truncation must never leave
// the cut ending in the hyphen that joined two words of the hostname.
func TestPeerNameTruncatesAtExactLabelLimit(t *testing.T) {
	serial := "C02XK1ABCD12" // 12 bytes, plus the joining hyphen = 13
	exact := strings.Repeat("h", maxPeerNameLength-13)
	if got, want := PeerName(serial, exact), serial+"-"+exact; got != want || len(got) != maxPeerNameLength {
		t.Fatalf("63-byte name altered: got %q (%d), want %q", got, len(got), want)
	}
	over := strings.Repeat("h", maxPeerNameLength-12)
	if got, want := PeerName(serial, over), serial+"-"+over[:maxPeerNameLength-13]; got != want {
		t.Fatalf("64-byte name: got %q, want %q", got, want)
	}
	// Byte 63 is the hyphen between "aaa…" and "tail": it is cut and the
	// trailing hyphen trimmed, leaving a 62-byte label.
	head := strings.Repeat("a", maxPeerNameLength-14)
	got := PeerName(serial, head+" tail")
	if want := serial + "-" + head; got != want {
		t.Fatalf("cut on separator: got %q, want %q", got, want)
	}
}

// Only the serial is uppercased; the hostname keeps its case, and non-ASCII
// letters and surrounding punctuation collapse into single interior hyphens.
func TestPeerNameSanitizesEachPartIndependently(t *testing.T) {
	cases := map[[2]string]string{
		{"c02xk1abcd12", "keiths-mac"}: "C02XK1ABCD12-keiths-mac",
		{"", "  ..Café Mini!! "}:       "Caf-Mini",
		{"-c02-", "__Studio__"}:        "C02-Studio",
		{"ünï", "mac"}:                 "N-mac",
		{"C02XK1ABCD12", "Mac mini"}:   "C02XK1ABCD12-Mac-mini",
	}
	for in, want := range cases {
		if got := PeerName(in[0], in[1]); got != want {
			t.Errorf("PeerName(%q, %q) = %q, want %q", in[0], in[1], got, want)
		}
	}
}

// An empty or quote-only serial value must yield "" so the name falls back to
// the hostname alone rather than a leading hyphen.
func TestPlatformSerialEmptyValue(t *testing.T) {
	for _, out := range []string{
		"    \"IOPlatformSerialNumber\" = \"\"\n",
		"    \"IOPlatformSerialNumber\" =   \n",
	} {
		serial := platformSerial([]byte(out))
		if serial != "" {
			t.Fatalf("platformSerial(%q) = %q, want empty", out, serial)
		}
		if got := PeerName(serial, "Studio"); got != "Studio" {
			t.Fatalf("PeerName with empty serial = %q, want Studio", got)
		}
	}
}

func TestTrimLocalDomain(t *testing.T) {
	for in, want := range map[string]string{
		"Studio.local":       "Studio",
		"Studio.local.":      "Studio",
		"Studio.LOCAL":       "Studio",
		"  Studio.local\n":   "Studio",
		"Studio.":            "Studio",
		"Studio":             "Studio",
		"mac.example.com":    "mac.example.com",
		"localhost":          "localhost",
		".local":             ".local",
		"Studio.localdomain": "Studio.localdomain",
	} {
		if got := trimLocalDomain(in); got != want {
			t.Errorf("trimLocalDomain(%q) = %q, want %q", in, got, want)
		}
	}
	if got := PeerName("", trimLocalDomain("Keiths-Mac-mini.local.")); got != "Keiths-Mac-mini" {
		t.Fatalf("PeerName from a rooted .local hostname = %q, want Keiths-Mac-mini", got)
	}
}
