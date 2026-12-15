package main

import (
	"context"
	"strings"
	"testing"
)

// The usage line printed for a bare `nexal` is the only command list a person
// sees, so every name in it must dispatch to a real command and an unknown name
// must still be refused. An unknown flag is passed so no advertised command gets
// far enough to read a config, contact anything or print.
func TestUsageListsOnlyCommandsThatDispatch(t *testing.T) {
	err := run(context.Background(), nil)
	if err == nil {
		t.Fatal("bare nexal must return its usage")
	}
	usage, ok := strings.CutPrefix(err.Error(), "usage: nexal ")
	if !ok {
		t.Fatalf("bare nexal error = %q, want the usage line", err)
	}
	names, _, _ := strings.Cut(usage, " ")
	commands := strings.Split(names, "|")
	if len(commands) < 30 {
		t.Fatalf("usage lists %d commands, want the full list: %q", len(commands), names)
	}
	for _, name := range commands {
		if name == "" || name == "version" {
			continue // version ignores flags and prints; it is checked below.
		}
		err := run(context.Background(), []string{name, "--not-a-real-flag-for-usage-test"})
		if err == nil {
			t.Errorf("%s accepted an unknown flag", name)
		} else if err.Error() == "unknown command" {
			t.Errorf("usage advertises %q but run does not dispatch it", name)
		}
	}
	if !strings.Contains("|"+names+"|", "|version|") {
		t.Error("usage must list version")
	}
	if err := run(context.Background(), []string{"no-such-command"}); err == nil || err.Error() != "unknown command" {
		t.Fatalf("unknown command error = %v, want \"unknown command\"", err)
	}
}
