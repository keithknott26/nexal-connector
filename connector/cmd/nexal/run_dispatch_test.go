package main

import (
	"context"
	"strings"
	"testing"
)

func TestRunDispatchRejectsMissingUnknownAndMalformedCommands(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"no arguments":                {nil, "usage: nexal"},
		"unknown command":             {[]string{"no-such-command"}, "unknown command"},
		"share-while-active no mode":  {[]string{"share-while-active"}, "share-while-active on|off"},
		"share-while-active bad mode": {[]string{"share-while-active", "maybe"}, "share-while-active on|off"},
	} {
		err := run(context.Background(), tc.args)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: want error containing %q, got %v", name, tc.want, err)
		}
	}
}
