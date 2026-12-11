package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"nexal/connector/internal/config"
)

type fakePeerNames struct{ address, name string }

func (f *fakePeerNames) PeerNames(context.Context, string) (json.RawMessage, error) {
	return json.RawMessage(`{"names":[]}`), nil
}
func (f *fakePeerNames) SetPeerName(_ context.Context, _ string, address, name string) (json.RawMessage, error) {
	f.address, f.name = address, name
	return json.RawMessage(`{"address":"` + address + `","name":"` + name + `"}`), nil
}

func TestPeerNamesSetReadsOneLineAndTrims(t *testing.T) {
	api := &fakePeerNames{}
	var out bytes.Buffer
	if err := runPeerNames(context.Background(), api, "host_1", "set", "100.86.63.60", strings.NewReader("  Build box  \nignored"), &out); err != nil {
		t.Fatal(err)
	}
	if api.address != "100.86.63.60" || api.name != "Build box" {
		t.Fatalf("got %q %q", api.address, api.name)
	}
}

func TestPeerNamesRefusesBadArguments(t *testing.T) {
	api := &fakePeerNames{}
	for _, c := range []struct{ action, address, input string }{
		{"set", "192.168.1.2", "x"},
		{"set", "100.128.0.1", "x"},
		{"list", "100.86.1.1", ""},
		{"rename", "", ""},
		{"set", "100.86.1.1", strings.Repeat("x", 61)},
		{"set", "100.86.1.1", "bad\x07"},
	} {
		if err := runPeerNames(context.Background(), api, "host_1", c.action, c.address, strings.NewReader(c.input), &bytes.Buffer{}); err == nil {
			t.Fatalf("%+v: expected an error", c)
		}
	}
}

type scriptedPeerNames struct {
	body json.RawMessage
	err  error
}

func (s scriptedPeerNames) PeerNames(context.Context, string) (json.RawMessage, error) {
	return s.body, s.err
}
func (s scriptedPeerNames) SetPeerName(context.Context, string, string, string) (json.RawMessage, error) {
	return s.body, s.err
}

func TestPeerNamesListWritesBodyAndDefaultsEmptyToObject(t *testing.T) {
	var out bytes.Buffer
	api := scriptedPeerNames{body: json.RawMessage(`{"names":[{"address":"100.86.1.1","name":"Lab"}]}`)}
	if err := runPeerNames(context.Background(), api, "host_1", "list", "", strings.NewReader(""), &out); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != `{"names":[{"address":"100.86.1.1","name":"Lab"}]}`+"\n" {
		t.Fatalf("unexpected list output %q", got)
	}
	out.Reset()
	if err := runPeerNames(context.Background(), scriptedPeerNames{}, "host_1", "list", "", strings.NewReader(""), &out); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "{}\n" {
		t.Fatalf("empty body must print {}, got %q", got)
	}
}

func TestPeerNamesPropagatesAPIErrorWithoutWriting(t *testing.T) {
	boom := errors.New("coordinator unreachable")
	for _, action := range []string{"list", "set"} {
		var out bytes.Buffer
		address := ""
		if action == "set" {
			address = "100.86.1.1"
		}
		err := runPeerNames(context.Background(), scriptedPeerNames{err: boom}, "host_1", action, address, strings.NewReader("Lab\n"), &out)
		if !errors.Is(err, boom) || out.Len() != 0 {
			t.Fatalf("%s: err=%v output=%q", action, err, out.String())
		}
	}
}

func TestPeerNamesInvalidNameHasStableCode(t *testing.T) {
	err := runPeerNames(context.Background(), scriptedPeerNames{}, "host_1", "set", "100.86.1.1", strings.NewReader("bad\x07"), &bytes.Buffer{})
	if errorCode(err) != "invalid_name" {
		t.Fatalf("expected invalid_name, got %v", err)
	}
}

func TestPeerNamesCommandRejectsBadInputBeforeLoadingConfig(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "config.json") // never created: validation must fail first
	for name, args := range map[string][]string{
		"no action":         {"--config", cfg},
		"unknown action":    {"--config", cfg, "--action", "explode"},
		"list with address": {"--config", cfg, "--action", "list", "--address", "100.64.0.1"},
		"set no address":    {"--config", cfg, "--action", "set"},
		"set bad address":   {"--config", cfg, "--action", "set", "--address", "10.0.0.1"},
	} {
		err := peerNamesCommand(context.Background(), args)
		var ce *codedError
		if !errors.As(err, &ce) || ce.code != "invalid_arguments" {
			t.Errorf("%s: expected invalid_arguments, got %v", name, err)
		}
	}
	if err := peerNamesCommand(context.Background(), []string{"--config", "relative.json", "--action", "list"}); err == nil {
		t.Fatal("expected relative config path to be rejected")
	}
	if err := checkPeerNameArgs("list", ""); err != nil {
		t.Fatalf("list without address should be valid: %v", err)
	}
	if err := checkPeerNameArgs("set", "100.64.0.1"); err != nil {
		t.Fatalf("set with mesh address should be valid: %v", err)
	}
}

func TestPeerNamesCommandRequiresEnrolledHost(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "config.json")
	c := config.Config{
		Version: 1, Coordinator: "http://127.0.0.1:1", Name: "M2 mini", Listen: "127.0.0.1:8788",
		Development: true, Paused: true, MemoryLimitBytes: 256 << 20,
		ReserveMemoryBytes: 4096 << 20, IdleSeconds: 300,
	}
	if err := config.Save(path, c); err != nil {
		t.Fatal(err)
	}
	err := peerNamesCommand(context.Background(), []string{"--action", "list", "--config", path})
	if err == nil || errorCode(err) != "not_enrolled" {
		t.Fatalf("unenrolled host: want not_enrolled, got %v", err)
	}
}

type failingReader struct{ err error }

func (f failingReader) Read([]byte) (int, error) { return 0, f.err }

func TestPeerNamesSetEmptyInputRemovesName(t *testing.T) {
	for _, input := range []string{"", "\n", "   \nignored"} {
		api := &fakePeerNames{name: "stale"}
		var out bytes.Buffer
		if err := runPeerNames(context.Background(), api, "host_1", "set", "100.86.1.1", strings.NewReader(input), &out); err != nil {
			t.Fatalf("%q: %v", input, err)
		}
		if api.address != "100.86.1.1" || api.name != "" {
			t.Fatalf("%q: want empty name for 100.86.1.1, got %q %q", input, api.address, api.name)
		}
	}
}

func TestPeerNamesSetPropagatesStdinReadErrorWithoutCallingAPI(t *testing.T) {
	boom := errors.New("stdin closed")
	api := &fakePeerNames{address: "untouched"}
	var out bytes.Buffer
	err := runPeerNames(context.Background(), api, "host_1", "set", "100.86.1.1", failingReader{boom}, &out)
	if !errors.Is(err, boom) || api.address != "untouched" || out.Len() != 0 {
		t.Fatalf("err=%v api=%+v output=%q", err, api, out.String())
	}
}

func TestPeerNamesSetHandlesCRLFAndOverlongInput(t *testing.T) {
	api := &fakePeerNames{}
	var out bytes.Buffer
	if err := runPeerNames(context.Background(), api, "host_1", "set", "100.86.1.1", strings.NewReader("Build box\r\nignored"), &out); err != nil {
		t.Fatal(err)
	}
	if api.name != "Build box" {
		t.Fatalf("CRLF line should be trimmed to %q, got %q", "Build box", api.name)
	}

	api = &fakePeerNames{address: "untouched"}
	out.Reset()
	err := runPeerNames(context.Background(), api, "host_1", "set", "100.86.1.1", strings.NewReader(strings.Repeat("a", 5000)), &out)
	var ce *codedError
	if !errors.As(err, &ce) || ce.code != "invalid_name" || api.address != "untouched" || out.Len() != 0 {
		t.Fatalf("overlong name: err=%v api=%+v output=%q", err, api, out.String())
	}
}

type failingPeerNamesWriter struct{ err error }

func (w failingPeerNamesWriter) Write([]byte) (int, error) { return 0, w.err }

func TestPeerNamesPropagatesOutputWriteError(t *testing.T) {
	boom := errors.New("stdout closed")
	err := runPeerNames(context.Background(), &fakePeerNames{}, "host_1", "list", "", strings.NewReader(""), failingPeerNamesWriter{err: boom})
	if !errors.Is(err, boom) {
		t.Fatalf("write failure must be returned, got %v", err)
	}
}

type errReader struct{ err error }

func (r errReader) Read([]byte) (int, error) { return 0, r.err }

type errWriter struct{ err error }

func (w errWriter) Write([]byte) (int, error) { return 0, w.err }

func TestPeerNamesSurfacesStdinReadAndOutputWriteErrors(t *testing.T) {
	boom := errors.New("io failure")
	api := &fakePeerNames{}
	err := runPeerNames(context.Background(), api, "host_1", "set", "100.86.1.1", errReader{boom}, &bytes.Buffer{})
	if !errors.Is(err, boom) || api.address != "" {
		t.Fatalf("stdin read error must abort before calling the API: err=%v api=%+v", err, api)
	}
	err = runPeerNames(context.Background(), api, "host_1", "list", "", strings.NewReader(""), errWriter{boom})
	if !errors.Is(err, boom) {
		t.Fatalf("output write error must be returned, got %v", err)
	}
}

func TestPeerNamesSetEmptyInputRemovesNameAndTrimsCRLF(t *testing.T) {
	for _, c := range []struct{ input, want string }{
		{"", ""},
		{"\n", ""},
		{"Lab\r\n", "Lab"},
	} {
		api := &fakePeerNames{name: "stale"}
		var out bytes.Buffer
		if err := runPeerNames(context.Background(), api, "host_1", "set", "100.86.1.1", strings.NewReader(c.input), &out); err != nil {
			t.Fatalf("%q: %v", c.input, err)
		}
		if api.name != c.want || api.address != "100.86.1.1" {
			t.Fatalf("%q: got name %q address %q, want %q", c.input, api.name, api.address, c.want)
		}
	}
}
