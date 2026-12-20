package pager

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Pattern claims to mirror the native guest's workload. The guest's seed lives in
// native/hvf_pager.c and its xorshift step in native/guest.S, so this reads both
// sources and checks Pattern against them: a change to either side alone would
// make the portable and native modes verify different data.
func TestPatternMatchesNativeGuestSources(t *testing.T) {
	csrc, err := os.ReadFile(filepath.Join("..", "native", "hvf_pager.c"))
	if err != nil {
		t.Fatal(err)
	}
	seedFn := regexp.MustCompile(`(?s)static uint64_t seed\(unsigned page\) \{(.*?)\}`).FindSubmatch(csrc)
	if seedFn == nil {
		t.Fatal("seed() not found in hvf_pager.c")
	}
	consts := regexp.MustCompile(`UINT64_C\((0x[0-9a-fA-F]+)\)`).FindAllSubmatch(seedFn[1], -1)
	if len(consts) != 2 || !bytes.Contains(seedFn[1], []byte("^")) || !bytes.Contains(seedFn[1], []byte("page+1")) {
		t.Fatalf("seed() no longer has the expected base ^ (page+1)*mult shape: %s", seedFn[1])
	}
	base, err := strconv.ParseUint(string(consts[0][1]), 0, 64)
	if err != nil {
		t.Fatal(err)
	}
	mult, err := strconv.ParseUint(string(consts[1][1]), 0, 64)
	if err != nil {
		t.Fatal(err)
	}

	asm, err := os.ReadFile(filepath.Join("..", "native", "guest.S"))
	if err != nil {
		t.Fatal(err)
	}
	fill, _, ok := strings.Cut(string(asm), "check:")
	if !ok {
		t.Fatal("check: label not found in guest.S")
	}
	type step struct {
		left  bool
		shift uint
	}
	var steps []step
	for _, m := range regexp.MustCompile(`eor x0, x0, x0, (lsl|lsr) #(\d+)`).FindAllStringSubmatch(fill, -1) {
		n, _ := strconv.Atoi(m[2])
		steps = append(steps, step{left: m[1] == "lsl", shift: uint(n)})
	}
	if len(steps) != 3 {
		t.Fatalf("guest fill loop has %d xorshift steps, want 3", len(steps))
	}

	for _, page := range []int{0, 1, 7, 255} {
		x := base ^ uint64(page+1)*mult
		want := make([]byte, PageSize)
		for i := 0; i < PageSize; i += 8 {
			binary.LittleEndian.PutUint64(want[i:], x)
			for _, s := range steps {
				if s.left {
					x ^= x << s.shift
				} else {
					x ^= x >> s.shift
				}
			}
		}
		if got := Pattern(page); !bytes.Equal(got, want) {
			t.Fatalf("page %d: Pattern differs from the native guest's workload", page)
		}
	}
	if bytes.Equal(Pattern(0), Pattern(1)) {
		t.Fatal("distinct pages share a pattern")
	}
}
