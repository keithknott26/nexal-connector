package lanshare

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateSharePathRefusesMissingAndNonDirectory(t *testing.T) {
	dir := t.TempDir()

	missing := filepath.Join(dir, "nope")
	err := ValidateSharePath(missing)
	if err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("missing path: want a does-not-exist refusal, got %v", err)
	}

	file := filepath.Join(dir, "file.txt")
	if werr := os.WriteFile(file, []byte("x"), 0o600); werr != nil {
		t.Fatal(werr)
	}
	err = ValidateSharePath(file)
	if err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Errorf("regular file: want a not-a-directory refusal, got %v", err)
	}
}

func TestDestinationURLWithoutUsernameAndWithoutHost(t *testing.T) {
	got, err := DestinationURL("mac-mini.local", "", "Backups")
	if err != nil {
		t.Fatalf("DestinationURL: %v", err)
	}
	if got != "smb://mac-mini.local/Backups" {
		t.Errorf("got %q, want smb://mac-mini.local/Backups", got)
	}
	if _, err := DestinationURL("", "user", "Backups"); err == nil {
		t.Error("accepted an empty host")
	}
}

// An '@' in the host would make the text before it the URL's username and the
// text after it the machine tmutil actually connects to.
func TestDestinationURLRefusesAnAtSignInTheHost(t *testing.T) {
	for _, host := range []string{"nas@elsewhere.example", "@mac-mini.local", "mac-mini.local@"} {
		for _, user := range []string{"", "kknott"} {
			if got, err := DestinationURL(host, user, "Backups"); err == nil {
				t.Errorf("DestinationURL(%q, %q) = %q, want an error", host, user, got)
			}
		}
	}
}

// An account name may contain '@'; it must not become a second userinfo
// delimiter in the URL.
func TestDestinationURLEncodesAnAtSignInTheUsername(t *testing.T) {
	got, err := DestinationURL("mac-mini.local", "kknott@example.com", "Backups")
	if err != nil {
		t.Fatalf("DestinationURL: %v", err)
	}
	if want := "smb://kknott%40example.com@mac-mini.local/Backups"; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}
