package sandbox

import (
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func goodImage() Image {
	return Image{URL: "https://cloud-images.example.org/u.img", SHA256: strings.Repeat("a", 64), Arch: "arm64", CloudInit: true}
}

func TestValidateImage(t *testing.T) {
	if err := ValidateImage(goodImage(), "arm64"); err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(*Image){
		"http url":      func(i *Image) { i.URL = "http://x.example/u.img" },
		"todo hash":     func(i *Image) { i.SHA256 = "TODO" },
		"todo suffix":   func(i *Image) { i.SHA256 = "todo-fill-me-in" },
		"empty hash":    func(i *Image) { i.SHA256 = "" },
		"short hash":    func(i *Image) { i.SHA256 = "abc123" },
		"non-hex hash":  func(i *Image) { i.SHA256 = strings.Repeat("z", 64) },
		"wrong arch":    func(i *Image) { i.Arch = "amd64" },
		"no cloud-init": func(i *Image) { i.CloudInit = false },
	}
	for name, mut := range cases {
		img := goodImage()
		mut(&img)
		if err := ValidateImage(img, "arm64"); err == nil {
			t.Errorf("%s: expected refusal", name)
		}
	}
	upper := goodImage()
	upper.SHA256 = strings.ToUpper(upper.SHA256)
	upper.Arch = "aarch64"
	if err := ValidateImage(upper, "arm64"); err != nil {
		t.Errorf("uppercase hash and aarch64 spelling should be accepted: %v", err)
	}
}

func TestNormalizeArch(t *testing.T) {
	for in, want := range map[string]string{"aarch64": "arm64", "ARM64": "arm64", "x86_64": "amd64", "amd64": "amd64"} {
		if got := NormalizeArch(in); got != want {
			t.Errorf("%s -> %s, want %s", in, got, want)
		}
	}
}

func TestNormalizeArchTrimsAndPassesThroughUnknown(t *testing.T) {
	for in, want := range map[string]string{
		"x64":         "amd64",
		"  AArch64\n": "arm64",
		" X86_64 ":    "amd64",
		" RISCV64 ":   "riscv64",
		"":            "",
	} {
		if got := NormalizeArch(in); got != want {
			t.Errorf("NormalizeArch(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIsQCOW2(t *testing.T) {
	dir := t.TempDir()
	q := filepath.Join(dir, "q")
	r := filepath.Join(dir, "r")
	e := filepath.Join(dir, "e")
	if err := os.WriteFile(q, []byte{'Q', 'F', 'I', 0xfb, 0, 0, 0, 3}, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r, []byte("rawrawraw"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{q: true, r: false, e: false} {
		got, err := IsQCOW2(path)
		if err != nil || got != want {
			t.Errorf("%s: got %v err %v want %v", filepath.Base(path), got, err, want)
		}
	}
}

func TestIsQCOW2ShortAndMissingFiles(t *testing.T) {
	dir := t.TempDir()
	short := filepath.Join(dir, "short")
	if err := os.WriteFile(short, []byte{'Q', 'F'}, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := IsQCOW2(short); err != nil || got {
		t.Fatalf("truncated magic = %v, %v; want false, nil", got, err)
	}
	if got, err := IsQCOW2(filepath.Join(dir, "missing")); err == nil || got {
		t.Fatalf("missing file = %v, %v; want false and an error", got, err)
	}
}

func TestParseImageDigest(t *testing.T) {
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 128)
	d, err := ParseImageDigest(" SHA256:" + strings.ToUpper(a))
	if err != nil || d.Algo != "sha256" || d.Hex != a || d.CacheKey() != a {
		t.Fatalf("%+v %v", d, err)
	}
	d, err = ParseImageDigest("sha512:" + b)
	if err != nil || d.CacheKey() != "sha512-"+b || d.String() != "sha512:"+b {
		t.Fatalf("%+v %v", d, err)
	}
	for _, bad := range []string{"", a, "sha256:" + b, "sha512:" + a, "md5:" + a, "sha256:", "sha256:" + strings.Repeat("g", 64), "sha512:../" + b[3:]} {
		if _, err := ParseImageDigest(bad); err == nil {
			t.Errorf("%q should be refused", bad)
		}
	}
}

func TestImageDigestResolution(t *testing.T) {
	a := strings.Repeat("a", 64)
	img := Image{URL: "https://x.example/u.raw", Arch: "arm64", CloudInit: true}
	// digest only
	img.DigestStr = "sha512:" + strings.Repeat("c", 128)
	if err := ValidateImage(img, "arm64"); err != nil {
		t.Fatal(err)
	}
	// digest wins over a legacy sha256 that is a different algorithm's companion
	img.SHA256 = a
	if err := ValidateImage(img, "arm64"); err != nil {
		t.Fatal(err)
	}
	// sha256 digest must agree with the legacy field
	img.DigestStr = "sha256:" + strings.Repeat("d", 64)
	if err := ValidateImage(img, "arm64"); err == nil {
		t.Fatal("disagreeing sha256/digest accepted")
	}
	img.DigestStr = "sha256:" + a
	if err := ValidateImage(img, "arm64"); err != nil {
		t.Fatal(err)
	}
	img.DigestStr = "sha1:abc"
	if err := ValidateImage(img, "arm64"); err == nil {
		t.Fatal("bad digest accepted")
	}
	// legacy only is unchanged
	img.DigestStr = ""
	if d, err := img.Digest(); err != nil || d.CacheKey() != a {
		t.Fatalf("%+v %v", d, err)
	}
}

func TestEnsureDigests(t *testing.T) {
	body := []byte("raw disk image bytes")
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(body) }))
	defer srv.Close()
	s256 := sha256.Sum256(body)
	s512 := sha512.Sum512(body)
	hex256, hex512 := hex.EncodeToString(s256[:]), hex.EncodeToString(s512[:])
	wrong := strings.Repeat("0", 128)
	mk := func(sha, digest string) Image {
		return Image{URL: srv.URL + "/u.raw", SHA256: sha, DigestStr: digest, Arch: HostArch(), CloudInit: true}
	}
	for name, tc := range map[string]struct {
		img  Image
		ok   bool
		file string
	}{
		"legacy sha256":   {mk(hex256, ""), true, hex256 + ".src"},
		"digest sha256":   {mk("", "sha256:"+hex256), true, hex256 + ".src"},
		"digest sha512":   {mk("", "sha512:"+hex512), true, "sha512-" + hex512 + ".src"},
		"sha512 mismatch": {mk("", "sha512:"+wrong), false, ""},
		"sha256 mismatch": {mk(wrong[:64], ""), false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			st := NewImageStore(dir, nil)
			st.HTTP = srv.Client()
			path, size, err := st.Ensure(context.Background(), tc.img)
			if !tc.ok {
				if err == nil {
					t.Fatal("expected mismatch refusal")
				}
				if ents, _ := os.ReadDir(dir); len(ents) != 0 {
					t.Fatalf("mismatched download left in cache: %v", ents)
				}
				return
			}
			if err != nil || size != int64(len(body)) || filepath.Base(path) != tc.file {
				t.Fatalf("path=%s size=%d err=%v", path, size, err)
			}
			// tampered cache is discarded and re-downloaded
			if err := os.WriteFile(path, []byte("evil"), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, size, err := st.Ensure(context.Background(), tc.img); err != nil || size != int64(len(body)) {
				t.Fatalf("size=%d err=%v", size, err)
			}
		})
	}
}

func TestRemoteSize(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodHead {
			t.Errorf("method = %s, want HEAD", r.Method)
		}
		switch r.URL.Path {
		case "/ok":
			w.Header().Set("Content-Length", "4096")
		case "/missing":
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	s := NewImageStore(t.TempDir(), nil)
	ctx := context.Background()
	if got := s.RemoteSize(ctx, srv.URL+"/ok"); got != 4096 {
		t.Errorf("ok size = %d, want 4096", got)
	}
	if got := s.RemoteSize(ctx, srv.URL+"/missing"); got != 0 {
		t.Errorf("404 size = %d, want 0", got)
	}
	if got := s.RemoteSize(ctx, "://bad url"); got != 0 {
		t.Errorf("bad url size = %d, want 0", got)
	}
	srv.Close()
	if got := s.RemoteSize(ctx, srv.URL+"/ok"); got != 0 {
		t.Errorf("unreachable size = %d, want 0", got)
	}
}

func TestNewImageStoreRedirectPolicy(t *testing.T) {
	check := NewImageStore(t.TempDir(), nil).HTTP.CheckRedirect
	httpsReq, _ := http.NewRequest(http.MethodGet, "https://mirror.example/x", nil)
	httpReq, _ := http.NewRequest(http.MethodGet, "http://mirror.example/x", nil)
	if err := check(httpsReq, make([]*http.Request, 1)); err != nil {
		t.Errorf("https redirect refused: %v", err)
	}
	if err := check(httpReq, make([]*http.Request, 1)); err == nil {
		t.Error("http redirect must be refused")
	}
	if err := check(httpsReq, make([]*http.Request, 5)); err == nil {
		t.Error("5th redirect must be refused")
	}
}

func TestDefaultStateDirsUnderApplicationSupport(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	base := filepath.Join(home, "Library", "Application Support", "Nexal")
	if got, err := DefaultImageDir(); err != nil || got != filepath.Join(base, "images") {
		t.Fatalf("DefaultImageDir = %q, %v", got, err)
	}
	if got, err := DefaultDevStateDir(); err != nil || got != filepath.Join(base, "devcontainers") {
		t.Fatalf("DefaultDevStateDir = %q, %v", got, err)
	}
}

func TestTrimOutput(t *testing.T) {
	if got := trimOutput([]byte("  cp: boom \n")); got != "cp: boom" {
		t.Fatalf("trimOutput whitespace = %q", got)
	}
	// Truncation at 300 bytes must not leave a split multi-byte rune behind.
	long := strings.Repeat("a", 299) + "é" // é straddles the 300-byte cut
	got := trimOutput([]byte(long))
	if !utf8.ValidString(got) {
		t.Fatalf("trimOutput produced invalid UTF-8: %q", got)
	}
	if len(got) != 299 {
		t.Fatalf("trimOutput len = %d, want 299", len(got))
	}
}

func TestCloneDiskFailsWithoutFallbackCopy(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "disk.img")
	err := CloneDisk(context.Background(), filepath.Join(dir, "missing-base.img"), dst, 1)
	if err == nil || !strings.Contains(err.Error(), "apfs clone failed") {
		t.Fatalf("CloneDisk with missing base = %v, want apfs clone failure", err)
	}
	if _, statErr := os.Stat(dst); statErr == nil {
		t.Fatal("CloneDisk must not leave a destination disk behind on failure")
	}
}

func TestCloneDiskRemovesCloneWhenGrowingFails(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "base.img")
	if err := os.WriteFile(base, []byte("base"), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "disk.img")
	orig := cloneFile
	t.Cleanup(func() { cloneFile = orig })
	// A plain copy stands in for the APFS clone, which is macOS-only.
	cloneFile = func(_ context.Context, base, dst string) ([]byte, error) {
		b, err := os.ReadFile(base)
		if err != nil {
			return nil, err
		}
		return nil, os.WriteFile(dst, b, 0o644)
	}
	// Just under 8 EiB: beyond what most filesystems allow for one file, so the
	// clone succeeds and growing it fails.
	err := CloneDisk(context.Background(), base, dst, (1<<33)-1)
	if err == nil {
		t.Skip("this filesystem accepted an 8 EiB sparse file")
	}
	if _, statErr := os.Stat(dst); !os.IsNotExist(statErr) {
		t.Fatalf("CloneDisk left the clone behind after %v (stat: %v)", err, statErr)
	}
}

type fakeConverter struct {
	calls int
	err   error
}

func (f *fakeConverter) ToRaw(_ context.Context, _, dst string) error {
	f.calls++
	if f.err != nil {
		_ = os.WriteFile(dst, []byte("partial"), 0o600)
		return f.err
	}
	return os.WriteFile(dst, []byte("raw-converted"), 0o600)
}

func TestEnsureQCOW2Conversion(t *testing.T) {
	body := append([]byte("QFI\xfb"), []byte("qcow2 payload")...)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(body) }))
	defer srv.Close()
	sum := sha256.Sum256(body)
	img := Image{URL: srv.URL + "/u.qcow2", SHA256: hex.EncodeToString(sum[:]), Arch: HostArch(), CloudInit: true}
	newStore := func(conv Converter) *ImageStore {
		st := NewImageStore(t.TempDir(), conv)
		st.HTTP = srv.Client()
		return st
	}

	if _, _, err := newStore(nil).Ensure(context.Background(), img); err == nil || !strings.Contains(err.Error(), "no converter") {
		t.Fatalf("nil converter err = %v", err)
	}

	failing := &fakeConverter{err: os.ErrInvalid}
	st := newStore(failing)
	if _, _, err := st.Ensure(context.Background(), img); err == nil || !strings.Contains(err.Error(), "conversion failed") {
		t.Fatalf("converter failure err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(st.Dir, img.SHA256+".raw.part")); err == nil {
		t.Fatal("failed conversion left a .part file behind")
	}

	ok := &fakeConverter{}
	st = newStore(ok)
	path, size, err := st.Ensure(context.Background(), img)
	if err != nil || !strings.HasSuffix(path, ".raw") || size != int64(len("raw-converted")) {
		t.Fatalf("path=%s size=%d err=%v", path, size, err)
	}
	if _, _, err := st.Ensure(context.Background(), img); err != nil || ok.calls != 1 {
		t.Fatalf("raw not reused: calls=%d err=%v", ok.calls, err)
	}
}

func TestHashFileMatchesStdlibDigestsAndReportsSize(t *testing.T) {
	path := filepath.Join(t.TempDir(), "blob")
	data := []byte("nexal image bytes")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	s256 := sha256.Sum256(data)
	s512 := sha512.Sum512(data)
	for algo, want := range map[string]string{"sha256": hex.EncodeToString(s256[:]), "sha512": hex.EncodeToString(s512[:])} {
		got, n, err := hashFile(path, ImageDigest{Algo: algo})
		if err != nil || got != want || n != int64(len(data)) {
			t.Fatalf("%s: got=%q n=%d err=%v", algo, got, n, err)
		}
	}
}

func TestHashFileErrorsOnMissingFileAndDirectory(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := hashFile(filepath.Join(dir, "missing"), ImageDigest{Algo: "sha256"}); err == nil {
		t.Fatal("hashFile of a missing file must fail")
	}
	if _, _, err := hashFile(dir, ImageDigest{Algo: "sha256"}); err == nil {
		t.Fatal("hashFile of a directory must fail")
	}
}

// With no home directory the default-path helpers must report the error rather
// than return a path rooted at the working directory.
func TestDefaultPathsFailWithoutHomeDirectory(t *testing.T) {
	t.Setenv("HOME", "")
	for name, fn := range map[string]func() (string, error){
		"DefaultImageDir":          DefaultImageDir,
		"DefaultDevStateDir":       DefaultDevStateDir,
		"DefaultHostingConfigPath": DefaultHostingConfigPath,
	} {
		if got, err := fn(); err == nil || got != "" {
			t.Errorf("%s with no HOME = %q, %v; want empty path and an error", name, got, err)
		}
	}
}

func TestDownloadRejectsBadResponsesAndLeavesNoPartFile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.Write([]byte("payload"))
		case "/huge":
			w.Header().Set("Content-Length", "34359738369") // MaxImageBytes+1
		default:
			http.Error(w, "nope", http.StatusForbidden)
		}
	}))
	want, err := ParseImageDigest("sha256:" + strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	st := NewImageStore(t.TempDir(), nil)
	ctx := context.Background()
	dest := filepath.Join(st.Dir, "img")

	if err := st.download(ctx, srv.URL+"/missing", dest, want); err == nil || !strings.Contains(err.Error(), "HTTP 403") {
		t.Errorf("non-200 err = %v", err)
	}
	if err := st.download(ctx, srv.URL+"/huge", dest, want); err == nil || !strings.Contains(err.Error(), "larger than the allowed maximum") {
		t.Errorf("oversized err = %v", err)
	}
	if err := st.download(ctx, "://bad url", dest, want); err == nil || !strings.Contains(err.Error(), "cannot construct") {
		t.Errorf("bad url err = %v", err)
	}
	// Digest mismatch must delete the partial file and not publish dest.
	if err := st.download(ctx, srv.URL+"/ok", dest, want); err == nil || !strings.Contains(err.Error(), "mismatch") {
		t.Errorf("mismatch err = %v", err)
	}
	for _, p := range []string{dest, dest + ".part"} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("%s left behind", p)
		}
	}
	// An unwritable destination directory is reported, not swallowed.
	if err := st.download(ctx, srv.URL+"/ok", filepath.Join(st.Dir, "no-such-dir", "img"), want); err == nil {
		t.Error("unwritable dest accepted")
	}
	srv.Close()
	if err := st.download(ctx, srv.URL+"/ok", dest, want); err == nil || !strings.Contains(err.Error(), "download failed") {
		t.Errorf("unreachable err = %v", err)
	}
}

// The success path: the clone is made private and grown to diskGB as a sparse
// file, while a base already larger than diskGB is left at its own size --
// truncating it down would cut off the guest's filesystem.
func TestCloneDiskMakesClonePrivateAndOnlyGrowsIt(t *testing.T) {
	orig := cloneFile
	t.Cleanup(func() { cloneFile = orig })
	// A sparse copy stands in for the APFS clone, which is macOS-only: the
	// base's first bytes, extended to the base's size without writing zeros.
	cloneFile = func(_ context.Context, base, dst string) ([]byte, error) {
		src, err := os.Open(base)
		if err != nil {
			return nil, err
		}
		defer src.Close()
		fi, err := src.Stat()
		if err != nil {
			return nil, err
		}
		out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return nil, err
		}
		defer out.Close()
		if _, err := io.CopyN(out, src, 4); err != nil {
			return nil, err
		}
		return nil, out.Truncate(fi.Size())
	}
	for _, c := range []struct {
		name     string
		baseSize int64
		diskGB   int
		want     int64
	}{
		{"grows a smaller base", 4096, 1, 1 << 30},
		{"keeps a larger base", (1 << 30) + 4096, 1, (1 << 30) + 4096},
		{"keeps a base of exactly diskGB", 1 << 30, 1, 1 << 30},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			base := filepath.Join(dir, "base.img")
			f, err := os.Create(base)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.Write([]byte("base")); err != nil {
				t.Fatal(err)
			}
			if err := f.Truncate(c.baseSize); err != nil {
				t.Fatal(err)
			}
			f.Close()
			dst := filepath.Join(dir, "disk.img")
			if err := CloneDisk(context.Background(), base, dst, c.diskGB); err != nil {
				t.Fatalf("CloneDisk: %v", err)
			}
			fi, err := os.Stat(dst)
			if err != nil {
				t.Fatal(err)
			}
			if fi.Size() != c.want {
				t.Fatalf("clone size = %d, want %d", fi.Size(), c.want)
			}
			if perm := fi.Mode().Perm(); perm != 0o600 {
				t.Fatalf("clone mode = %o, want 600", perm)
			}
			head := make([]byte, 4)
			g, err := os.Open(dst)
			if err != nil {
				t.Fatal(err)
			}
			defer g.Close()
			if _, err := io.ReadFull(g, head); err != nil || string(head) != "base" {
				t.Fatalf("clone lost the base's contents: %q %v", head, err)
			}
		})
	}
}
