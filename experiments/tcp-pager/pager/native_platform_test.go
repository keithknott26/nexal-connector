package pager

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Off Apple silicon the native modes must refuse before touching the helper
// path or the page session, while still describing the bounded workload they
// were asked to run so the lab report names what was declined.
func TestNativeRefusesOffAppleSiliconBeforeRunningHelper(t *testing.T) {
	if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" {
		t.Skip("platform gate only applies off Apple silicon")
	}
	c, peer := fakeClient()
	defer c.Close()
	defer peer.Close()
	marker := filepath.Join(t.TempDir(), "ran")
	helper := filepath.Join(t.TempDir(), "helper")
	if err := os.WriteFile(helper, []byte("#!/bin/sh\ntouch "+marker+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, run := range map[string]func(context.Context, *Client, int, string) (Report, error){
		"Native": Native, "NativeObserved": NativeObserved,
	} {
		r, err := run(context.Background(), c, 1, helper)
		if err == nil || !strings.Contains(err.Error(), "Apple-silicon") {
			t.Fatalf("%s: err %v, want platform refusal", name, err)
		}
		if r.Mode != "native HVF CPU-fault pager" || r.LogicalBytes != 2*PageSize || r.CachePayloadLimitBytes != PageSize {
			t.Fatalf("%s: report %+v does not describe the requested workload", name, r)
		}
		if r.NativeHVFExecuted || r.Verified || r.VerifiedBytes != 0 {
			t.Fatalf("%s: refused run reported success %+v", name, r)
		}
		if st := c.Stats(); st.Gets != 0 || st.Puts != 0 {
			t.Fatalf("%s: refused run touched the page session %+v", name, st)
		}
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("helper ran despite platform refusal: %v", err)
	}
}
