package pool

import (
	"errors"
	"strings"
	"testing"
)

func TestBlobNameRejectsUnsafeInput(t *testing.T) {
	digest := strings.Repeat("ab", 32)
	got, err := blobName(Cache, digest)
	if err != nil || got != string(Cache)+"."+digest {
		t.Fatalf("blobName(Cache) = %q, %v", got, err)
	}
	for _, tc := range []struct {
		class  StorageClass
		digest string
	}{
		{StorageClass("bogus"), digest},
		{Cache, "../" + digest[3:]},
		{Cache, strings.ToUpper(digest)},
		{Cache, digest[:63]},
		{Cache, ""},
	} {
		if _, err := blobName(tc.class, tc.digest); !errors.Is(err, ErrUnsafePath) {
			t.Errorf("blobName(%q, %q) err = %v, want ErrUnsafePath", tc.class, tc.digest, err)
		}
	}
}

func TestManifestNameRoundTrip(t *testing.T) {
	name := manifestName("my.key-1", 42)
	key, version, ok := parseManifestName(name)
	if !ok || key != "my.key-1" || version != 42 {
		t.Fatalf("parseManifestName(%q) = %q, %d, %v", name, key, version, ok)
	}
}

func TestParseManifestNameRejectsMalformed(t *testing.T) {
	for _, name := range []string{
		"",
		"manifest.key.00000000000000000001",      // no .json suffix
		"key.00000000000000000001.json",          // no manifest. prefix
		"manifest.00000000000000000001.json",     // no key
		"manifest..00000000000000000001.json",    // empty key
		"manifest.key.1.json",                    // version not zero-padded to 20
		"manifest.key.00000000000000000000.json", // version zero
		"manifest.key.0000000000000000000a.json", // non-numeric version
		"manifest.k/y.00000000000000000001.json", // invalid key
	} {
		if _, _, ok := parseManifestName(name); ok {
			t.Errorf("parseManifestName(%q) accepted a malformed name", name)
		}
	}
}

func TestStrictJSONRejectsTrailingDataAndUnknownFields(t *testing.T) {
	type doc struct {
		A int `json:"a"`
	}
	var d doc
	if err := strictJSON([]byte(`{"a":1}`), &d); err != nil || d.A != 1 {
		t.Fatalf("valid document: %v, %+v", err, d)
	}
	if err := strictJSON([]byte(`{"a":1}{"a":2}`), &doc{}); !errors.Is(err, ErrInvalid) {
		t.Errorf("trailing document err = %v, want ErrInvalid", err)
	}
	if err := strictJSON([]byte(`{"a":1,"b":2}`), &doc{}); err == nil {
		t.Error("unknown field was accepted")
	}
}
