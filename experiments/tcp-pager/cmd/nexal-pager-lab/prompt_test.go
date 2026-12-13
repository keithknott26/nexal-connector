package main

import (
	"bufio"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
)

// promptWith runs promptLine with stdin fed from input and returns the answer,
// the error and everything written to stderr.
func promptWith(t *testing.T, label, input string) (string, error, string) {
	t.Helper()
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	savedIn, savedErr := os.Stdin, os.Stderr
	os.Stdin, os.Stderr = inR, errW
	t.Cleanup(func() { os.Stdin, os.Stderr = savedIn, savedErr })

	go func() {
		io.WriteString(inW, input)
		inW.Close()
	}()
	stderr := make(chan string, 1)
	go func() {
		b, _ := io.ReadAll(errR)
		stderr <- string(b)
	}()

	answer, promptErr := promptLine(label)
	os.Stdin, os.Stderr = savedIn, savedErr
	errW.Close()
	inR.Close()
	return answer, promptErr, <-stderr
}

func TestPromptLineTrimsAnswerAndShowsLabel(t *testing.T) {
	answer, err, stderr := promptWith(t, "Fingerprint: ", "  ab:cd  \nignored\n")
	if err != nil || answer != "ab:cd" {
		t.Fatalf("answer %q err %v", answer, err)
	}
	if stderr != "Fingerprint: " {
		t.Fatalf("label not written to stderr exactly: %q", stderr)
	}
}

func TestPromptLineAcceptsFinalLineWithoutNewline(t *testing.T) {
	if answer, err, _ := promptWith(t, "", "ab:cd"); err != nil || answer != "ab:cd" {
		t.Fatalf("answer %q err %v", answer, err)
	}
}

func TestPromptLineRefusesClosedInput(t *testing.T) {
	answer, err, _ := promptWith(t, "Fingerprint: ", "")
	if err == nil || answer != "" || !strings.Contains(err.Error(), "supply the explicit flag") {
		t.Fatalf("answer %q err %v", answer, err)
	}
}

func TestPromptLineRefusesOversizedLine(t *testing.T) {
	answer, err, _ := promptWith(t, "", strings.Repeat("a", 5000)+"\n")
	if !errors.Is(err, bufio.ErrTooLong) || answer != "" {
		t.Fatalf("answer %d bytes err %v, want ErrTooLong", len(answer), err)
	}
}
