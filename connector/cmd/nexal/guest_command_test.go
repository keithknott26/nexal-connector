package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// guestCommand must reject malformed invocations before touching the config,
// the keychain or the network.
func TestGuestCommandRejectsBadInvocations(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "config.json")
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"no action", nil, "guest requires"},
		{"unknown action", []string{"bogus", "--config", cfg}, "unknown guest action"},
		{"redeem without stdin flag", []string{"redeem", "--config", cfg}, "--code-stdin required"},
		{"relative config", []string{"status", "--config", "relative.json"}, "absolute path"},
		{"positional argument", []string{"status", "--config", cfg, "extra"}, "unexpected positional"},
		{"unknown flag", []string{"status", "--nope"}, "invalid command flags"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := guestCommand(context.Background(), tc.args)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("guestCommand(%v) = %v, want error containing %q", tc.args, err, tc.want)
			}
		})
	}
}

// redeem reads the invitation code from stdin only; oversize or malformed
// input must be rejected before any config, keychain or network access.
func TestGuestRedeemRejectsBadStdinCode(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "config.json")
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{"oversize", strings.Repeat("A", 128), "invalid invitation code"},
		{"empty", "", ""},
		{"malformed", "not a code!", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			old := os.Stdin
			os.Stdin = r
			t.Cleanup(func() { os.Stdin = old; r.Close() })
			go func() { _, _ = w.WriteString(tc.input); w.Close() }()
			err = guestCommand(context.Background(), []string{"redeem", "--code-stdin", "--config", cfg})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("redeem(%q) = %v, want error containing %q", tc.input, err, tc.want)
			}
			if _, statErr := os.Stat(cfg); statErr == nil {
				t.Fatal("config must not be created when the code is rejected")
			}
		})
	}
}
