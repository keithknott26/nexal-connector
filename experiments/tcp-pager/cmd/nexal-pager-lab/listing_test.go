package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"

	"nexal/experiments/tcp-pager/lab"
)

// runCapturing invokes run() like runWith and returns what it wrote to stdout.
func runCapturing(t *testing.T, args ...string) (string, error) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	saved := os.Stdout
	os.Stdout = w
	done := make(chan []byte, 1)
	go func() {
		b, _ := io.ReadAll(r)
		done <- b
	}()
	runErr := runWith(t, args...)
	os.Stdout = saved
	w.Close()
	out := <-done
	r.Close()
	return string(out), runErr
}

// assertNoLabStorage fails if a listing command created lab storage: the
// listing commands are read-only and must never reserve a run directory.
func assertNoLabStorage(t *testing.T) {
	t.Helper()
	entries, err := os.ReadDir(os.Getenv("HOME"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("listing created state in HOME: %v", entries)
	}
}

func TestRunAddressesPrintsPrivateIPsAsJSONArray(t *testing.T) {
	out, err := runCapturing(t, "addresses")
	if err != nil {
		t.Fatal(err)
	}
	assertNoLabStorage(t)
	var got []string
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("output %q is not a JSON string array: %v", out, err)
	}
	// Never null: with no private address the lab still prints [].
	if got == nil {
		t.Fatalf("output %q decoded to null", out)
	}
	want, err := lab.Addresses()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("addresses printed %q, lab reports %q", got, want)
	}
}

func TestRunAddressesDetailsPrintsNetworkMetadata(t *testing.T) {
	out, err := runCapturing(t, "addresses", "--details")
	if err != nil {
		t.Fatal(err)
	}
	assertNoLabStorage(t)
	var got []lab.NetworkAddress
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("output %q is not a JSON array of addresses: %v", out, err)
	}
	if got == nil {
		t.Fatalf("output %q decoded to null", out)
	}
	want, err := lab.NetworkAddresses()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("addresses --details printed %+v, lab reports %+v", got, want)
	}
}

func TestRunNetworksListsNumberedConnectionsWithoutStartingDonor(t *testing.T) {
	out, err := runCapturing(t, "networks")
	if err != nil {
		t.Fatal(err)
	}
	assertNoLabStorage(t)
	addresses, err := lab.NetworkAddresses()
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) == 0 || lines[0] != "IP address | Connection type | Interface | macOS hardware port" {
		t.Fatalf("missing header in %q", out)
	}
	for i, a := range addresses {
		if want := fmt.Sprintf("%d) %s", i+1, a.Label()); i+1 >= len(lines) || lines[i+1] != want {
			t.Fatalf("listing %q is missing line %q", out, want)
		}
	}
	if len(addresses) == 0 && !strings.Contains(out, "No active private IP addresses found.") {
		t.Fatalf("empty listing does not say so: %q", out)
	}
	if !strings.Contains(out, "Listing only.") || !strings.Contains(out, "do not verify peer reachability") {
		t.Fatalf("listing is missing its read-only caveats: %q", out)
	}
}
