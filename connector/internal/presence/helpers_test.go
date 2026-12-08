package presence

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"nexal/connector/internal/sysinfo"
)

func TestCleanInfoStripsControlsAndBoundsLength(t *testing.T) {
	in := sysinfo.Info{
		Name:     "mac\x00book\n\t\x7f-1",
		OS:       strings.Repeat("a", maxInfoText+50),
		Location: "Berlin",
	}
	out := cleanInfo(in)
	if out.Name != "macbook-1" {
		t.Fatalf("control characters not stripped: %q", out.Name)
	}
	if len(out.OS) != maxInfoText {
		t.Fatalf("OS length = %d, want %d", len(out.OS), maxInfoText)
	}
	if out.Location != "Berlin" {
		t.Fatalf("clean field altered: %q", out.Location)
	}
}

func TestCleanInfoStripsC1Controls(t *testing.T) {
	// U+009B is CSI: a terminal treats it like ESC [, so it must not survive.
	out := cleanInfo(sysinfo.Info{Name: "mac\u009b31mbook\u0085", Model: "Mäc\u0080"})
	if out.Name != "mac31mbook" {
		t.Fatalf("C1 controls not stripped from name: %q", out.Name)
	}
	if out.Model != "Mäc" {
		t.Fatalf("C1 control not stripped (or non-ASCII altered) in model: %q", out.Model)
	}
}

func TestCleanInfoKeepsValidUTF8WhenBoundCutsARune(t *testing.T) {
	// 3-byte runes after one ASCII byte, so the 120-byte bound lands mid-rune.
	out := cleanInfo(sysinfo.Info{Name: "x" + strings.Repeat("€", maxInfoText)})
	if !utf8.ValidString(out.Name) {
		t.Fatalf("truncated name is not valid UTF-8: %q", out.Name)
	}
	if want := "x" + strings.Repeat("€", (maxInfoText-1)/3); out.Name != want {
		t.Fatalf("name = %q (%d bytes), want %d bytes", out.Name, len(out.Name), len(want))
	}
}

// Every string field of sysinfo.Info arrives from another host, so every one
// must be cleaned. Walking the struct by reflection means a field added later
// cannot be left out of cleanInfo's list unnoticed, as Serial once was.
func TestCleanInfoCoversEveryTextField(t *testing.T) {
	var in sysinfo.Info
	v := reflect.ValueOf(&in).Elem()
	dirty := "a\x1b[31m\u009b" + strings.Repeat("b", maxInfoText+50)
	texts := 0
	for i := 0; i < v.NumField(); i++ {
		if v.Field(i).Kind() == reflect.String {
			v.Field(i).SetString(dirty)
			texts++
		}
	}
	if texts == 0 {
		t.Fatal("sysinfo.Info has no string fields; this test no longer checks anything")
	}
	out := reflect.ValueOf(cleanInfo(in))
	want := ("a[31m" + strings.Repeat("b", maxInfoText))[:maxInfoText]
	for i := 0; i < out.NumField(); i++ {
		if out.Field(i).Kind() != reflect.String {
			continue
		}
		if got := out.Field(i).String(); got != want {
			t.Errorf("%s was not cleaned: %d bytes, %q", out.Type().Field(i).Name, len(got), got)
		}
	}
}

func TestShouldReportInfo(t *testing.T) {
	base := sysinfo.Info{Name: "a"}
	if !shouldReportInfo(base, base, false, 0) {
		t.Fatal("first report must always be sent")
	}
	if shouldReportInfo(base, base, true, time.Second) {
		t.Fatal("unchanged info inside the refresh interval must not be resent")
	}
	if !shouldReportInfo(base, base, true, InfoRefreshInterval) {
		t.Fatal("refresh interval elapsed must resend")
	}
}

func TestSleepCtx(t *testing.T) {
	if err := sleepCtx(context.Background(), time.Millisecond); err != nil {
		t.Fatalf("sleep returned %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := sleepCtx(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled sleep = %v, want context.Canceled", err)
	}
}
