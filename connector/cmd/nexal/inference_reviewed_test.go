package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"nexal/connector/internal/inference"
)

// `nexal inference reviewed` lists exactly the one-click models of the catalog merged with the
// shipped reviewed pins, in the same order, as one JSON document or one line per model.
func TestInferenceReviewedListsShippedPins(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "config.json")
	c, err := inference.LoadCatalogWithPins(inferenceDirOf(cfg))
	if err != nil {
		t.Fatal(err)
	}
	want := inference.ReviewedModels(c)

	var runErr error
	out := captureStdout(t, func() {
		runErr = inferenceCommand(context.Background(), []string{"reviewed", "--json", "--config", cfg})
	})
	if runErr != nil {
		t.Fatal(runErr)
	}
	var doc struct {
		SchemaVersion int                       `json:"schemaVersion"`
		Models        []inference.ReviewedModel `json:"models"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("not one JSON document: %v\n%s", err, out)
	}
	if doc.SchemaVersion != 1 || doc.Models == nil || !reflect.DeepEqual(doc.Models, want) {
		t.Fatalf("got %+v, want schemaVersion 1 and models %+v", doc, want)
	}

	out = captureStdout(t, func() {
		runErr = inferenceCommand(context.Background(), []string{"reviewed", "--config", cfg})
	})
	if runErr != nil {
		t.Fatal(runErr)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(want) == 0 {
		if out != "No model has been reviewed for this version yet.\n" {
			t.Fatalf("empty list printed %q", out)
		}
		return
	}
	if len(lines) != len(want) {
		t.Fatalf("got %d lines, want %d:\n%s", len(lines), len(want), out)
	}
	for i, m := range want {
		if lines[i] != m.ID+"  "+m.Revision+"  "+m.DisplayName {
			t.Fatalf("line %d = %q, want model %+v", i, lines[i], m)
		}
	}
}

// A pins.json the owner can no longer trust (here: readable by others) fails the command with a coded
// error instead of silently listing the shipped pins alone; bad arguments are invalid_arguments.
func TestInferenceReviewedRejectsBadPinsAndArguments(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "config.json")
	dir := inferenceDirOf(cfg)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inference.PinsPath(dir), []byte(`{"schemaVersion":1,"pins":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(inference.PinsPath(dir), 0o644); err != nil {
		t.Fatal(err)
	}
	var runErr error
	out := captureStdout(t, func() {
		runErr = inferenceCommand(context.Background(), []string{"reviewed", "--json", "--config", cfg})
	})
	if runErr == nil || errCode(runErr) == "" || !strings.Contains(runErr.Error(), "mode 0600") {
		t.Fatalf("got %#v, want a coded error about pins.json's mode", runErr)
	}
	if out != "" {
		t.Fatalf("printed %q before failing", out)
	}

	for name, args := range map[string][]string{
		"positional":      {"reviewed", "extra", "--config", cfg},
		"unknown flag":    {"reviewed", "--nope"},
		"relative config": {"reviewed", "--config", "config.json"},
	} {
		if err := inferenceCommand(context.Background(), args); errCode(err) != "invalid_arguments" {
			t.Errorf("%s: got %#v, want invalid_arguments", name, err)
		}
	}
}
