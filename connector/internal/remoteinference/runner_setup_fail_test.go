package remoteinference

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A failed setup step ends the task with the helper's last output line and never goes on to
// download or serve the model; a pool task runs `pool-setup` in place of `setup`.
func TestSetupFailureIsReportedAndStopsBeforeInstall(t *testing.T) {
	for _, tc := range []struct {
		name, poolID, wantCmd string
	}{
		{"single", "", "setup"},
		{"pool", "pool_1", "pool-setup"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := filepath.Join(t.TempDir(), "calls")
			exe := script(t, `echo "$2" >> `+calls+`
case "$2" in setup|pool-setup) printf 'checking runtime\nruntime is missing\n\n'; exit 3;; esac
exit 0`)
			c := &fakeCoord{tasks: []Task{{ID: "rinf_setup_" + tc.name, ModelID: "m", PoolID: tc.poolID, State: "pending"}}}
			r := &Runner{Coord: c, HostID: "h", Exe: exe, Address: func() string { return "127.0.0.1" }}
			r.Once(context.Background())
			wait(t, func() bool { return c.last().State == "failed" })
			if g := c.last(); g.Step != "setup" || g.Detail != "runtime is missing" {
				t.Fatalf("failure report = %+v, want step setup with the last output line", g)
			}
			b, err := os.ReadFile(calls)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Fields(string(b)); len(got) != 1 || got[0] != tc.wantCmd {
				t.Fatalf("helper subcommands = %v, want only [%s]", got, tc.wantCmd)
			}
		})
	}
}
