package main

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// remote-test must report endpoint/range failures as a coded remote_test_failed
// error (so the menu-bar app can branch on it) before touching the network.
func TestInferenceRemoteTestWrapsFailuresAsCodedError(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"calls below range", []string{"100.64.0.1:8010", "--calls", "1"}, "calls must be between 2 and 60"},
		{"calls above range", []string{"100.64.0.1:8010", "--calls", "61"}, "calls must be between 2 and 60"},
	}
	for _, tc := range cases {
		err := inferenceRemoteTest(context.Background(), tc.args)
		var ce *codedError
		if !errors.As(err, &ce) || ce.code != "remote_test_failed" {
			t.Fatalf("%s: expected remote_test_failed coded error, got %v", tc.name, err)
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: expected %q, got %v", tc.name, tc.want, err)
		}
	}
}
