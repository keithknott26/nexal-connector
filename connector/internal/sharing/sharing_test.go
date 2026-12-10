package sharing

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// stub replaces the three package seams for one test and restores them.
type stub struct {
	// open is the set of ports that answer. Commands may add to it.
	open map[string]bool
	// calls records every privileged command as "name arg arg".
	calls []string
	// fail maps a command prefix to the error it returns.
	fail map[string]error
	// opens maps a command prefix to the port it makes answer.
	opens map[string]string
	uid   int
	goos  string
}

func install(t *testing.T, s *stub) {
	t.Helper()
	oldListening, oldRun, oldEUID, oldPlatform, oldGrace := listening, runRoot, euid, platform, systemsetupGrace
	t.Cleanup(func() {
		listening, runRoot, euid, platform, systemsetupGrace = oldListening, oldRun, oldEUID, oldPlatform, oldGrace
	})
	// One probe, no real sleep: the stub's ports change only when a command runs.
	systemsetupGrace = 0
	if s.open == nil {
		s.open = map[string]bool{}
	}
	listening = func(_ context.Context, tcpPort string) bool { return s.open[tcpPort] }
	runRoot = func(_ context.Context, name string, args ...string) error {
		line := strings.Join(append([]string{name}, args...), " ")
		s.calls = append(s.calls, line)
		for prefix, err := range s.fail {
			if strings.HasPrefix(line, prefix) {
				return err
			}
		}
		for prefix, tcpPort := range s.opens {
			if strings.HasPrefix(line, prefix) {
				s.open[tcpPort] = true
			}
		}
		return nil
	}
	euid = func() int { return s.uid }
	platform = s.goos
}

func TestValidAndServicesCoverExactlyThreeIdentifiers(t *testing.T) {
	for _, id := range []string{ScreenSharing, FileSharing, SecureShell} {
		if !Valid(id) {
			t.Fatalf("%q must be valid", id)
		}
	}
	for _, id := range []string{"", "screen sharing", "ssh", "SECURE-SHELL", "vnc"} {
		if Valid(id) {
			t.Fatalf("%q must not be valid", id)
		}
	}
	if got := Services(); len(got) != 3 {
		t.Fatalf("Services() = %v, want three identifiers", got)
	}
	for _, id := range Services() {
		if !Valid(id) || port(id) == "" {
			t.Fatalf("Services() returned %q with no port", id)
		}
	}
}

func TestStatusReportsEveryServiceFromThePortProbe(t *testing.T) {
	s := &stub{open: map[string]bool{"22": true, "445": true}, uid: 0, goos: "darwin"}
	install(t, s)
	state, err := Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{SecureShell: true, FileSharing: true, ScreenSharing: false}
	for service, on := range want {
		if state[service] != on {
			t.Fatalf("%s = %v, want %v", service, state[service], on)
		}
	}
	if len(state) != 3 {
		t.Fatalf("status has %d entries, want 3", len(state))
	}
	if len(s.calls) != 0 {
		t.Fatalf("Status must spawn nothing, ran %v", s.calls)
	}
}

func TestStatusReportsNoMapWhenTheContextEnded(t *testing.T) {
	install(t, &stub{uid: 0, goos: "darwin"})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	state, err := Status(ctx)
	if err == nil || state != nil {
		t.Fatalf("cancelled Status = %v, %v; want nil map and an error", state, err)
	}
}

// A probe interrupted by the context fails the same way a refused connect
// does. When that happened on the last service there was no later ctx check,
// so Status returned a complete map claiming the service was off.
func TestStatusReportsNoMapWhenTheContextEndsDuringTheLastProbe(t *testing.T) {
	install(t, &stub{uid: 0, goos: "darwin"})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	services := Services()
	last := port(services[len(services)-1])
	listening = func(_ context.Context, tcpPort string) bool {
		if tcpPort == last {
			cancel() // the dial is abandoned mid-flight and reports false
			return false
		}
		return true
	}
	state, err := Status(ctx)
	if !errors.Is(err, context.Canceled) || state != nil {
		t.Fatalf("Status cancelled during the last probe = %v, %v; want nil map and context.Canceled", state, err)
	}
}

// A probe that answered is evidence the service is on even if ctx ends right
// after it, so a late cancellation does not discard a complete, true reading.
func TestStatusKeepsAnAnsweredLastProbeWhenTheContextEndsAfterIt(t *testing.T) {
	install(t, &stub{uid: 0, goos: "darwin"})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	services := Services()
	last := port(services[len(services)-1])
	listening = func(_ context.Context, tcpPort string) bool {
		if tcpPort == last {
			cancel()
		}
		return true
	}
	state, err := Status(ctx)
	if err != nil || len(state) != 3 || !state[services[len(services)-1]] {
		t.Fatalf("Status = %v, %v; want all three services on and no error", state, err)
	}
}

func TestEnableRefusesFileSharingBeforeTouchingAnything(t *testing.T) {
	s := &stub{uid: 0, goos: "darwin"}
	install(t, s)
	if err := Enable(context.Background(), FileSharing); !errors.Is(err, ErrFileSharingManual) {
		t.Fatalf("file sharing enable = %v, want ErrFileSharingManual", err)
	}
	if len(s.calls) != 0 {
		t.Fatalf("file sharing must run no commands, ran %v", s.calls)
	}
}

func TestEnableRefusesUnknownServiceAndNonRootAndNonDarwin(t *testing.T) {
	s := &stub{uid: 0, goos: "darwin"}
	install(t, s)
	if err := Enable(context.Background(), "printer-sharing"); !errors.Is(err, ErrUnknownService) {
		t.Fatalf("unknown service = %v, want ErrUnknownService", err)
	}
	s2 := &stub{uid: 501, goos: "darwin"}
	install(t, s2)
	if err := Enable(context.Background(), ScreenSharing); !errors.Is(err, ErrNotRoot) {
		t.Fatalf("non-root enable = %v, want ErrNotRoot", err)
	}
	if len(s2.calls) != 0 {
		t.Fatalf("non-root enable must run no commands, ran %v", s2.calls)
	}
	s3 := &stub{uid: 0, goos: "linux"}
	install(t, s3)
	if err := Enable(context.Background(), ScreenSharing); !errors.Is(err, ErrUnsupportedPlatform) {
		t.Fatalf("non-darwin enable = %v, want ErrUnsupportedPlatform", err)
	}
	if len(s3.calls) != 0 {
		t.Fatalf("non-darwin enable must run no commands, ran %v", s3.calls)
	}
}

func TestEnableScreenSharingUsesLaunchctlAndWaitsForThePort(t *testing.T) {
	s := &stub{uid: 0, goos: "darwin",
		opens: map[string]string{"/bin/launchctl bootstrap": "5900"}}
	install(t, s)
	if err := Enable(context.Background(), ScreenSharing); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"/bin/launchctl enable system/com.apple.screensharing",
		"/bin/launchctl bootstrap system /System/Library/LaunchDaemons/com.apple.screensharing.plist",
	}
	if len(s.calls) != len(want) {
		t.Fatalf("calls = %v, want %v", s.calls, want)
	}
	for i := range want {
		if s.calls[i] != want[i] {
			t.Fatalf("call %d = %q, want %q", i, s.calls[i], want[i])
		}
	}
}

func TestEnableSecureShellPrefersSystemsetupAndFallsBackToLaunchctl(t *testing.T) {
	s := &stub{uid: 0, goos: "darwin", opens: map[string]string{"/usr/sbin/systemsetup": "22"}}
	install(t, s)
	if err := Enable(context.Background(), SecureShell); err != nil {
		t.Fatal(err)
	}
	if len(s.calls) != 1 || !strings.HasPrefix(s.calls[0], "/usr/sbin/systemsetup -f -setremotelogin on") {
		t.Fatalf("calls = %v, want systemsetup only", s.calls)
	}

	s2 := &stub{uid: 0, goos: "darwin",
		fail:  map[string]error{"/usr/sbin/systemsetup": errors.New("requires Full Disk Access")},
		opens: map[string]string{"/bin/launchctl bootstrap": "22"}}
	install(t, s2)
	if err := Enable(context.Background(), SecureShell); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"/usr/sbin/systemsetup -f -setremotelogin on",
		"/bin/launchctl enable system/com.openssh.sshd",
		"/bin/launchctl bootstrap system /System/Library/LaunchDaemons/ssh.plist",
	}
	if len(s2.calls) != len(want) {
		t.Fatalf("calls = %v, want %v", s2.calls, want)
	}
	for i := range want {
		if s2.calls[i] != want[i] {
			t.Fatalf("call %d = %q, want %q", i, s2.calls[i], want[i])
		}
	}
}

// Without Full Disk Access systemsetup exits 0 and leaves SSH off. That is the
// case the launchctl fallback exists for, so a zero exit with a closed port
// must still reach it.
func TestEnableSecureShellFallsBackWhenSystemsetupExitsZeroButSSHStaysOff(t *testing.T) {
	s := &stub{uid: 0, goos: "darwin", opens: map[string]string{"/bin/launchctl bootstrap": "22"}}
	install(t, s)
	if err := Enable(context.Background(), SecureShell); err != nil {
		t.Fatalf("enable = %v, want the launchctl fallback to bring SSH up", err)
	}
	want := []string{
		"/usr/sbin/systemsetup -f -setremotelogin on",
		"/bin/launchctl enable system/com.openssh.sshd",
		"/bin/launchctl bootstrap system /System/Library/LaunchDaemons/ssh.plist",
	}
	if strings.Join(s.calls, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls = %v, want %v", s.calls, want)
	}
}

// A cancelled wait proves nothing about systemsetup, so it must not be read as
// "SSH stayed off" and spend two more privileged commands on a dead context.
func TestEnableSecureShellDoesNotFallBackWhenTheContextEnded(t *testing.T) {
	s := &stub{uid: 0, goos: "darwin"}
	install(t, s)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Enable(ctx, SecureShell); !errors.Is(err, ErrNotListening) {
		t.Fatalf("enable = %v, want ErrNotListening", err)
	}
	if len(s.calls) != 1 {
		t.Fatalf("calls = %v, want systemsetup only", s.calls)
	}
}

func TestEnableIsANoOpWhenTheServiceIsAlreadyListening(t *testing.T) {
	s := &stub{uid: 0, goos: "darwin", open: map[string]bool{"5900": true}}
	install(t, s)
	if err := Enable(context.Background(), ScreenSharing); err != nil {
		t.Fatal(err)
	}
	if len(s.calls) != 0 {
		t.Fatalf("an already-listening service must not be bounced, ran %v", s.calls)
	}
}

func TestEnableFailsWhenThePortNeverComesUp(t *testing.T) {
	// Every command "succeeds" and nothing starts listening: the honest answer
	// is a failure, not the zero exit status.
	s := &stub{uid: 0, goos: "darwin"}
	install(t, s)
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // keeps the ten-second wait from running for real
	err := Enable(ctx, ScreenSharing)
	if !errors.Is(err, ErrNotListening) {
		t.Fatalf("enable = %v, want ErrNotListening", err)
	}
}

func TestEnableReportsTheCommandErrorWhenThePortStaysClosed(t *testing.T) {
	s := &stub{uid: 0, goos: "darwin",
		fail: map[string]error{"/bin/launchctl bootstrap": errors.New("Bootstrap failed: 5: Input/output error")}}
	install(t, s)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := Enable(ctx, ScreenSharing)
	if err == nil || !strings.Contains(err.Error(), "Bootstrap failed") {
		t.Fatalf("enable = %v, want the command's own output", err)
	}
}

func TestLabelNamesEveryServiceForTheOwner(t *testing.T) {
	for _, service := range Services() {
		if Label(service) == service {
			t.Fatalf("%s has no owner-facing label", service)
		}
	}
}

func TestSortedServicesIsStable(t *testing.T) {
	got := SortedServices(map[string]bool{SecureShell: true, ScreenSharing: false, FileSharing: true})
	want := []string{FileSharing, ScreenSharing, SecureShell}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("SortedServices = %v, want %v", got, want)
		}
	}
}

func TestControlDelegatesToStatusAndEnable(t *testing.T) {
	s := &stub{open: map[string]bool{"22": true}, uid: 0, goos: "darwin"}
	install(t, s)
	var c Control
	state, err := c.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !state[SecureShell] || state[ScreenSharing] {
		t.Fatalf("Control.Status = %v, want only %s on", state, SecureShell)
	}
	if err := c.Enable(context.Background(), FileSharing); !errors.Is(err, ErrFileSharingManual) {
		t.Fatalf("Control.Enable(file sharing) = %v, want ErrFileSharingManual", err)
	}
	if err := c.Enable(context.Background(), SecureShell); err != nil {
		t.Fatalf("Control.Enable on an already-listening service = %v, want nil", err)
	}
}

func TestLabelAndPortFallThroughForUnknownService(t *testing.T) {
	if got := Label("bogus"); got != "bogus" {
		t.Fatalf("Label(unknown) = %q, want the id echoed back", got)
	}
	if got := port("bogus"); got != "" {
		t.Fatalf("port(unknown) = %q, want empty", got)
	}
	for service, want := range map[string]string{ScreenSharing: "5900", FileSharing: "445", SecureShell: "22"} {
		if got := port(service); got != want {
			t.Fatalf("port(%s) = %q, want %q", service, got, want)
		}
	}
}

func TestWaitListeningSeesAPortThatComesUpMidWait(t *testing.T) {
	s := &stub{uid: 0, goos: "darwin"}
	install(t, s)
	polls := 0
	listening = func(context.Context, string) bool { polls++; return polls >= 2 }
	if !waitListening(context.Background(), ScreenSharing) {
		t.Fatal("waitListening = false, want true once the port answers")
	}
	if polls != 2 {
		t.Fatalf("polls = %d, want 2", polls)
	}
}
func TestWaitListeningReturnsFalseWhenContextEnds(t *testing.T) {
	s := &stub{uid: 0, goos: "darwin"}
	install(t, s)
	ctx, cancel := context.WithCancel(context.Background())
	polls := 0
	listening = func(context.Context, string) bool {
		polls++
		cancel()
		return false
	}
	if waitListening(ctx, ScreenSharing) {
		t.Fatal("waitListening = true, want false when the context ends before the port answers")
	}
	if polls != 1 {
		t.Fatalf("polls = %d, want 1: a cancelled wait must stop probing", polls)
	}
}
