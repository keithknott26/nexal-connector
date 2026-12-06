package sandbox

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"
)

func TestParseDFFree(t *testing.T) {
	out := "Filesystem   1024-blocks      Used Available Capacity  Mounted on\n/dev/disk3s5  976490576 500000000 123456789    81%    /System/Volumes/Data\n"
	got, err := ParseDFFree(out)
	if err != nil || got != 123456789<<10 {
		t.Fatalf("got %d err %v", got, err)
	}
	if _, err := ParseDFFree("garbage"); err == nil {
		t.Fatal("expected error")
	}
}

// A filesystem name containing spaces shifts every column; Available must still
// be the field before Capacity, not whatever lands fourth from the left.
func TestParseDFFreeFilesystemNameWithSpaces(t *testing.T) {
	const hdr = "Filesystem 1024-blocks Used Available Capacity Mounted on\n"
	for name, line := range map[string]string{
		"smb share":         "//user@nas/My Share 1000 600 400 60% /Volumes/My Share",
		"two spaces":        "//user@nas/A B C 1000 600 400 60% /Volumes/x",
		"automount map":     "map auto_home 1000 600 400 60% /System/Volumes/Data/home",
		"mount with spaces": "/dev/disk5s1 1000 600 400 60% /Volumes/Disk 1 2 3 4% full",
		"plain":             "/dev/disk3s5 1000 600 400 60% /",
	} {
		got, err := ParseDFFree(hdr + line + "\n")
		if err != nil || got != 400<<10 {
			t.Errorf("%s: got %d err %v, want %d", name, got, err, 400<<10)
		}
	}
}

// A kilobyte count too large to express in bytes is refused, not wrapped.
func TestParseDFFreeOverflow(t *testing.T) {
	const hdr = "Filesystem 1024-blocks Used Available Capacity Mounted on\n"
	if got, err := ParseDFFree(hdr + "/dev/x 1 2 18014398509481984 5% /\n"); err == nil {
		t.Fatalf("expected error, got %d", got)
	}
	got, err := ParseDFFree(hdr + "/dev/x 1 2 18014398509481983 5% /\n")
	if err != nil || got != 18014398509481983<<10 {
		t.Fatalf("got %d err %v", got, err)
	}
}

func TestParseDFFreeMalformed(t *testing.T) {
	for name, out := range map[string]string{
		"empty":          "",
		"header only":    "Filesystem 1024-blocks Used Available Capacity Mounted on\n",
		"too few fields": "Filesystem 1024-blocks Used Available\n/dev/disk3s5 1 2\n",
		"non-numeric":    "Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/disk3s5 1 2 lots 5% /\n",
		"negative":       "Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/disk3s5 1 2 -4 5% /\n",
	} {
		if _, err := ParseDFFree(out); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
	// Only the last line is read, and trailing blank lines are tolerated.
	got, err := ParseDFFree("hdr\n\n/dev/x 10 5 7 40% /\n\n")
	if err != nil || got != 7<<10 {
		t.Fatalf("got %d err %v", got, err)
	}
}

func TestParseOnBattery(t *testing.T) {
	if !ParseOnBattery("Now drawing from 'Battery Power'\n -InternalBattery-0 (id=1) 80%; discharging") {
		t.Fatal("battery not detected")
	}
	if ParseOnBattery("Now drawing from 'AC Power'\n") {
		t.Fatal("AC misread as battery")
	}
}

func TestRenderLaunchdPlist(t *testing.T) {
	p := RenderLaunchdPlist("systems.nexal.vmhost.a", "/Applications/Nexal & Co/nexal-vmhost", "/tmp/a.json", "/tmp/a.log")
	for _, want := range []string{"<string>systems.nexal.vmhost.a</string>", "Nexal &amp; Co", "<string>--spec</string>", "<key>KeepAlive</key>\n\t<false/>"} {
		if !strings.Contains(p, want) {
			t.Errorf("plist missing %q\n%s", want, p)
		}
	}
}

func TestTaskRedaction(t *testing.T) {
	tk := Task{TaskID: "t1", SandboxID: "s1", Kind: KindCreate, SetupKey: "SECRETKEY", VNCPassword: "SECRETPW"}
	if s := tk.String(); strings.Contains(s, "SECRET") {
		t.Fatalf("String leaks: %s", s)
	}
}

func TestValidateTask(t *testing.T) {
	good := Task{TaskID: "t1", SandboxID: "s-1", Kind: KindDelete}
	if err := ValidateTask(good); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Task{
		{TaskID: "", SandboxID: "s", Kind: KindCreate},
		{TaskID: "t", SandboxID: "../etc", Kind: KindCreate},
		{TaskID: "t", SandboxID: "s", Kind: "explode"},
	} {
		if ValidateTask(bad) == nil {
			t.Errorf("expected rejection of %+v", bad)
		}
	}
}

func TestSystemHostFactsReportsMemoryFailureWithCPUs(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("hw.memsize exists on macOS; the failure path needs another OS")
	}
	f, err := SystemHost{}.Facts(context.Background(), t.TempDir())
	if err == nil || err.Error() != "cannot read host memory" {
		t.Fatalf("Facts err = %v, want cannot read host memory", err)
	}
	if f.CPUs != runtime.NumCPU() || f.MemoryMB != 0 {
		t.Fatalf("Facts = %+v, want CPUs filled and nothing else", f)
	}
}

func TestSystemHostFactsWithStubbedTools(t *testing.T) {
	orig := execRunner
	t.Cleanup(func() { execRunner = orig })
	stub := func(batt []byte, battErr error) {
		execRunner = func(_ context.Context, name string, _ ...string) ([]byte, error) {
			switch name {
			case "/usr/sbin/sysctl":
				return []byte("17179869184\n"), nil
			case "/bin/df":
				return []byte("Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/x 10 5 7 40% /\n"), nil
			case "/usr/bin/pmset":
				return batt, battErr
			}
			return nil, errors.New("unexpected tool " + name)
		}
	}

	stub([]byte("Now drawing from 'Battery Power'\n"), nil)
	f, err := SystemHost{}.Facts(context.Background(), "/tmp")
	if err != nil || f.MemoryMB != 16384 || f.FreeDisk != 7<<10 || !f.OnBattery || f.PowerUnknown {
		t.Fatalf("battery facts = %+v err %v", f, err)
	}

	// A failing pmset (desktop Mac, sandboxed) is non-fatal: power is unknown.
	stub(nil, errors.New("no pmset"))
	f, err = SystemHost{}.Facts(context.Background(), "/tmp")
	if err != nil || !f.PowerUnknown || f.OnBattery {
		t.Fatalf("unknown-power facts = %+v err %v", f, err)
	}
}

func TestSystemHostFactsToolFailures(t *testing.T) {
	orig := execRunner
	t.Cleanup(func() { execRunner = orig })
	for name, c := range map[string]struct{ memOut, failTool string }{
		"sysctl fails":   {"1\n", "/usr/sbin/sysctl"},
		"sysctl garbage": {"lots\n", ""},
		"df fails":       {"1048576\n", "/bin/df"},
	} {
		execRunner = func(_ context.Context, tool string, _ ...string) ([]byte, error) {
			if tool == c.failTool {
				return nil, errors.New("boom")
			}
			if tool == "/usr/sbin/sysctl" {
				return []byte(c.memOut), nil
			}
			return []byte("garbage"), nil
		}
		if _, err := (SystemHost{}).Facts(context.Background(), "/tmp"); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}
