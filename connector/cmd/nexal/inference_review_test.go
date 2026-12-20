package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nexal/connector/internal/inference"
)

func TestReviewRefusesMutableRevisionAndWrongFile(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "reviewed-pins.json")
	if err := os.WriteFile(good, []byte(`{"schemaVersion":1,"pins":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "config.json")
	for name, args := range map[string][]string{
		"branch name":  {"qwen3-4b-q4", "--revision", "main", "--out", good, "--config", cfg},
		"short hash":   {"qwen3-4b-q4", "--revision", "abc123", "--out", good, "--config", cfg},
		"wrong file":   {"qwen3-4b-q4", "--revision", strings.Repeat("a", 40), "--out", filepath.Join(dir, "other.json"), "--config", cfg},
		"missing file": {"qwen3-4b-q4", "--revision", strings.Repeat("a", 40), "--out", filepath.Join(dir, "x", "reviewed-pins.json"), "--config", cfg},
	} {
		err := inferenceReview(context.Background(), args)
		if err == nil || errCode(err) != "invalid_arguments" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if b, _ := os.ReadFile(good); string(b) != `{"schemaVersion":1,"pins":{}}` {
		t.Fatal("the file was changed by a refused review")
	}
}

func TestReviewLatestRejectsBadArgsAndUnknownModel(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "config.json")
	for name, tc := range map[string]struct {
		args []string
		code string
	}{
		"no model id":     {[]string{"--config", cfg}, "invalid_arguments"},
		"relative config": {[]string{"qwen3-4b-q4", "--config", "config.json"}, "invalid_arguments"},
		"unknown model":   {[]string{"not-a-catalog-model", "--config", cfg}, "model_not_found"},
	} {
		err := inferenceReviewLatest(context.Background(), tc.args)
		if err == nil || errCode(err) != tc.code {
			t.Errorf("%s: want code %s, got %v", name, tc.code, err)
		}
	}
}

func TestReadReviewedRejectsDirectoryAndCorruptFile(t *testing.T) {
	dir := t.TempDir()
	if _, err := readReviewed(dir); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("a directory must be refused as not a file: %v", err)
	}
	bad := filepath.Join(dir, "reviewed-pins.json")
	if err := os.WriteFile(bad, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readReviewed(bad); err == nil {
		t.Fatal("corrupt pins JSON must be refused")
	}
	// The review command reports the same failure as invalid_arguments and leaves the file alone.
	cfg := filepath.Join(dir, "config.json")
	err := inferenceReview(context.Background(), []string{"qwen3-4b-q4", "--revision", strings.Repeat("a", 40), "--out", bad, "--config", cfg})
	if err == nil || errCode(err) != "invalid_arguments" {
		t.Fatalf("want invalid_arguments, got %v", err)
	}
	if b, _ := os.ReadFile(bad); string(b) != "{not json" {
		t.Fatal("the file was changed by a refused review")
	}
}

func TestReviewRefusesCorruptPinsFileAndMissingOut(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.json")
	corrupt := filepath.Join(dir, "reviewed-pins.json")
	const junk = `{not json`
	if err := os.WriteFile(corrupt, []byte(junk), 0o644); err != nil {
		t.Fatal(err)
	}
	rev := strings.Repeat("a", 40)
	for name, args := range map[string][]string{
		"corrupt pins file": {"qwen3-4b-q4", "--revision", rev, "--out", corrupt, "--config", cfg},
		"missing --out":     {"qwen3-4b-q4", "--revision", rev, "--config", cfg},
		"missing revision":  {"qwen3-4b-q4", "--out", corrupt, "--config", cfg},
	} {
		err := inferenceReview(context.Background(), args)
		if err == nil || errCode(err) != "invalid_arguments" {
			t.Errorf("%s: want invalid_arguments, got %v", name, err)
		}
	}
	if b, _ := os.ReadFile(corrupt); string(b) != junk {
		t.Fatal("a refused review modified the pins file")
	}
}

// The pinned revision must be the exact lowercase 40-hex commit: uppercase hex, a
// 41-char value, and trailing whitespace/newline (which `$` alone would not catch in
// some regex flavours) must all be refused before any file is read or network used.
func TestReviewRefusesMalformedRevisionShapes(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "reviewed-pins.json")
	cfg := filepath.Join(dir, "config.json")
	for name, rev := range map[string]string{
		"uppercase hex":    strings.Repeat("A", 40),
		"too long":         strings.Repeat("a", 41),
		"trailing newline": strings.Repeat("a", 40) + "\n",
		"non-hex":          strings.Repeat("g", 40),
	} {
		err := inferenceReview(context.Background(), []string{"qwen3-4b-q4", "--revision", rev, "--out", out, "--config", cfg})
		if err == nil || errCode(err) != "invalid_arguments" {
			t.Errorf("%s: want invalid_arguments, got %v", name, err)
		}
	}
	if _, err := os.Stat(out); err == nil {
		t.Fatal("a refused review must not create the pins file")
	}
}

func TestReplaceReviewedSwapsFileAndCleansUpOnFailure(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "reviewed-pins.json")
	if err := os.WriteFile(out, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := replaceReviewed(out, []byte("new\n")); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(out); string(got) != "new\n" {
		t.Fatalf("content %q", got)
	}
	if _, err := os.Stat(out + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("temp file left after success: %v", err)
	}

	// A non-empty directory in the target's place makes the rename fail after
	// the temp file was written; the temp file must not be left beside it.
	blocked := filepath.Join(t.TempDir(), "reviewed-pins.json")
	if err := os.MkdirAll(filepath.Join(blocked, "child"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := replaceReviewed(blocked, []byte("new\n")); err == nil {
		t.Fatal("rename onto a directory succeeded")
	}
	if _, err := os.Stat(blocked + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("temp file left after failed rename: %v", err)
	}
}

// An id that is not in the catalog is refused by the pinner before any Hugging
// Face request, and the refusal leaves no trace: the pins file is untouched, no
// sibling ".tmp" appears next to it, and the scratch hashing directory is removed.
func TestReviewRefusesUnknownModelOfflineWithoutLeavingFiles(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "reviewed-pins.json")
	const pins = `{"schemaVersion":1,"pins":{}}`
	if err := os.WriteFile(out, []byte(pins), 0o644); err != nil {
		t.Fatal(err)
	}
	scratch := t.TempDir()
	t.Setenv("TMPDIR", scratch)
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // any network attempt would fail with a cancellation, not model_not_found
	err := inferenceReview(ctx, []string{"not-a-catalog-model", "--revision", strings.Repeat("a", 40), "--out", out, "--config", filepath.Join(dir, "config.json")})
	if err == nil || errCode(err) != "model_not_found" {
		t.Fatalf("want model_not_found, got %v", err)
	}
	if b, _ := os.ReadFile(out); string(b) != pins {
		t.Fatal("a refused review modified the pins file")
	}
	if _, err := os.Stat(out + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("a refused review left %s.tmp behind (stat err %v)", out, err)
	}
	if left, _ := os.ReadDir(scratch); len(left) != 0 {
		t.Fatalf("a refused review left scratch entries behind: %v", left)
	}
}

func TestReviewStatusLine(t *testing.T) {
	sha := strings.Repeat("a", 40)
	old := strings.Repeat("b", 40)
	for _, tc := range []struct{ reviewed, want string }{
		{"", "Not reviewed yet"},
		{sha, "Up to date"},
		{old, "Behind: the shipped pin is " + old},
	} {
		if got := reviewStatusLine(tc.reviewed, sha); !strings.HasPrefix(got, tc.want) {
			t.Errorf("reviewed %q: got %q, want prefix %q", tc.reviewed, got, tc.want)
		}
	}
}

// The main-branch commit comes straight from the Hugging Face API; only a
// 40-hex id may be shown for review or pinned by --latest.
func TestMainCommitRefusesAnythingButA40HexCommit(t *testing.T) {
	good := strings.Repeat("ab", 20)
	if got, err := mainCommit(inference.RepoInfo{SHA: good}); err != nil || got != good {
		t.Fatalf("valid commit: got %q err %v", got, err)
	}
	for _, sha := range []string{"", "main", strings.Repeat("a", 39), strings.Repeat("a", 41), strings.Repeat("AB", 20), strings.Repeat("g", 40), good + "\n"} {
		got, err := mainCommit(inference.RepoInfo{SHA: sha})
		if got != "" || errCode(err) != "api_invalid" {
			t.Fatalf("sha %q: got %q code %q err %v", sha, got, errCode(err), err)
		}
	}
}
