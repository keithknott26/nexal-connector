package diaglog

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRedactSecrets(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"bearer", "Authorization: Bearer abc.def-123", "Authorization: Bearer [redacted]"},
		{"basic auth", "Authorization: Basic dXNlcjpwdw==", "Authorization: Basic [redacted]"},
		{"proxy basic auth", "proxy-authorization: basic dXNlcjpwdw== x", "proxy-authorization: basic [redacted] x"},
		{"json basic auth", `{"Authorization":"Basic dXNlcjpwdw=="}`, `{"Authorization":"Basic [redacted]"}`},
		{"url userinfo", "dial https://user:pw@host/x", "dial https://[redacted]@host/x"},
		{"url userinfo with @ in password", "dial https://user:p@ss@host/x", "dial https://[redacted]@host/x"},
		{"url token as username", "clone https://abc123tok@github.com/o/r", "clone https://[redacted]@github.com/o/r"},
		{"url userinfo with empty password", "dial https://user:@host/x", "dial https://[redacted]@host/x"},
		{"two urls", "a https://u:p@h/x b https://v:q@i/y", "a https://[redacted]@h/x b https://[redacted]@i/y"},
		{"json secret", `{"api_key":"hunter2"}`, `{"api_key"` + `:"[redacted]"}`},
		{"kv password", "password=hunter2 next", `password="[redacted]" next`},
		{"prefixed token", "got ghp_abcdefgh12345678 ok", "got [redacted] ok"},
		{"mac", "iface AA:bb:CC:dd:EE:ff up", "iface [mac] up"},
		{"private key", "x -----BEGIN RSA PRIVATE KEY-----\nabc\n-----END RSA PRIVATE KEY----- y", "x [redacted private key] y"},
	}
	for _, c := range cases {
		if got := Redact(c.in); got != c.want {
			t.Errorf("%s: Redact(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
}

func TestRedactKeepsHarmlessText(t *testing.T) {
	for _, in := range []string{
		"token=true",
		"password: null",
		"secret=12345",
		"plain log line with no secrets",
		"basic setup done",
		strings.Repeat("a", 40), // long run without digits is not key-like
	} {
		if got := Redact(in); got != in {
			t.Errorf("Redact(%q) = %q, want unchanged", in, got)
		}
	}
}

func TestRedactLongMixedRun(t *testing.T) {
	in := "key " + strings.Repeat("aB3", 12) + " end"
	if got := Redact(in); got != "key [redacted] end" {
		t.Errorf("got %q", got)
	}
}

func TestRedactKeepsHarmlessSecretFieldValues(t *testing.T) {
	for _, in := range []string{
		`{"token":true}`,
		`{"token":null}`,
		`{"password":""}`,
		`token=42`,
		`secret_ttl=3.5`,
		`{"api_key":"[redacted]"}`,
	} {
		if got := Redact(in); got != in {
			t.Errorf("Redact(%q) = %q, want unchanged", in, got)
		}
	}
}

func TestRedactLongRun(t *testing.T) {
	mixed := strings.Repeat("aB3", 12) // 36 chars, letters and digits
	if got := Redact("key " + mixed + " end"); got != "key [redacted] end" {
		t.Errorf("mixed long run not redacted: %q", got)
	}
	digits := strings.Repeat("7", 40)
	if got := Redact(digits); got != digits {
		t.Errorf("digit-only run should be kept: %q", got)
	}
	letters := strings.Repeat("a", 40)
	if got := Redact(letters); got != letters {
		t.Errorf("letter-only run should be kept: %q", got)
	}
}

func TestHarmlessValue(t *testing.T) {
	for _, v := range []string{"", `""`, "true", "FALSE", "Null", "[redacted]", `"[REDACTED]"`, "12345", "1.2.3", `"42"`} {
		if !harmlessValue(v) {
			t.Errorf("harmlessValue(%q) = false, want true", v)
		}
	}
	for _, v := range []string{"abc123", "hunter2", `"s3cr3t"`, "1.2.x", "yes"} {
		if harmlessValue(v) {
			t.Errorf("harmlessValue(%q) = true, want false", v)
		}
	}
}

func TestIsLetter(t *testing.T) {
	for _, r := range "azAZmM" {
		if !isLetter(r) {
			t.Errorf("isLetter(%q) = false, want true", r)
		}
	}
	for _, r := range "09_-+/=é@[`{" {
		if isLetter(r) {
			t.Errorf("isLetter(%q) = true, want false", r)
		}
	}
}

// A JSON body logged as a slog string attribute reaches the log tail with its
// quotes backslash-escaped; a secret in it must not survive on that account.
func TestRedactSecretsInEscapedJSON(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"escaped body",
			`{"msg":"pair failed","body":"{\"setup_key\":\"hunter2-short\",\"ok\":false}"}`,
			`{"msg":"pair failed","body":"{\"setup_key\":\"[redacted]\",\"ok\":false}"}`},
		{"space after colon and inside value",
			`{"err":"bad response {\"token\": \"abc def\"}"}`,
			`{"err":"bad response {\"token\": \"[redacted]\"}"}`},
		{"escaped quote inside value",
			`{"body":"{\"password\":\"a\\\"b c\",\"n\":1}"}`,
			`{"body":"{\"password\":\"[redacted]\",\"n\":1}"}`},
	}
	for _, c := range cases {
		got := Redact(c.in)
		if got != c.want {
			t.Errorf("%s: Redact(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
		if !json.Valid([]byte(got)) {
			t.Errorf("%s: redacted line is no longer valid JSON: %s", c.name, got)
		}
	}
	for _, in := range []string{
		`{"body":"{\"token\":true}"}`,
		`{"body":"{\"password\":\"\"}"}`,
		`{"body":"{\"api_key\":\"[redacted]\"}"}`,
		`{"body":"{\"token_ttl\":42}"}`,
	} {
		if got := Redact(in); got != in {
			t.Errorf("Redact(%q) = %q, want unchanged", in, got)
		}
	}
}

// wol.ParseMAC accepts aa-bb-cc-dd-ee-ff as well as the colon form, so a MAC
// can reach a log in either spelling and the bundle promises both are gone.
func TestRedactMACAddressesInEitherSpelling(t *testing.T) {
	for in, want := range map[string]string{
		"wake aa:bb:cc:dd:ee:01 sent": "wake [mac] sent",
		"wake aa-bb-cc-dd-ee-01 sent": "wake [mac] sent",
		"mac=AA-BB-CC-DD-EE-01":       "mac=[mac]",
		// Not addresses: mixed separators, too few octets, a dashed timestamp.
		"aa:bb-cc:dd-ee:01":         "aa:bb-cc:dd-ee:01",
		"build aa-bb-cc-dd-ee":      "build aa-bb-cc-dd-ee",
		"at 2026-12-08T01-02-03 ok": "at 2026-12-08T01-02-03 ok",
	} {
		if got := Redact(in); got != want {
			t.Errorf("Redact(%q) = %q, want %q", in, got, want)
		}
	}
}
