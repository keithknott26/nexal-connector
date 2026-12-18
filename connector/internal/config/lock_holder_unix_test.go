//go:build darwin || linux

package config

import (
	"os"
	"path/filepath"
	"testing"
)

// readHolder turns whatever the lock file holds into the parenthetical of the "already
// running" refusal. A record that is partial (a holder that crashed between Truncate and
// WriteAt, or a hand-edited file) must still yield whatever is known, and junk must
// degrade to "" so the caller falls back to the plain message instead of printing noise.
func TestReadHolderPartialAndMalformedRecords(t *testing.T) {
	cases := []struct {
		name, content, want string
	}{
		{"empty", "", ""},
		{"both", "pid 42\nconfig /a/config.json\n", "pid 42, config /a/config.json"},
		{"pid only", "pid 42\n", "pid 42"},
		{"config only", "config /a/config.json\n", "config /a/config.json"},
		{"order independent", "config /a b/config.json\npid 7\n", "pid 7, config /a b/config.json"},
		{"surrounding whitespace", "  pid  9  \r\n\tconfig  /c.json \n", "pid 9, config /c.json"},
		{"unrelated lines only", "hello\nworld\n", ""},
		{"prefix without value", "pid \nconfig \n", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), machineLockName)
			if err := os.WriteFile(p, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			f, err := os.Open(p)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if got := readHolder(f); got != tc.want {
				t.Errorf("readHolder(%q) = %q, want %q", tc.content, got, tc.want)
			}
		})
	}
}
