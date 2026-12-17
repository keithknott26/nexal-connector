// nexal-security-normalize is an offline EVE adapter, not a live sensor.
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"nexal/connector/internal/cybersecurity"
	"os"
	"time"
)

func main() {
	source := flag.String("source-id", "", "Persistent opaque capture ID (not a filename)")
	rules := flag.String("rules-version", "", "Installed public ruleset version, using letters/digits/_/-")
	flag.Parse()
	if *source == "" || *rules == "" || flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "source-id and rules-version required; read EVE JSONL from stdin")
		os.Exit(2)
	}
	// Checked before any input is read. NormalizeEVE would refuse these too, but
	// only once it met an alert: a capture with no alerts exited 0 under an
	// unusable ruleset version, and the same invocation then failed on the first
	// capture that had one, blaming the event's line. The values are not echoed.
	if cybersecurity.ValidateEVESource(*source, *rules) != nil {
		fmt.Fprintln(os.Stderr, "source-id and rules-version must be letters/digits/_/- (at most 80 and 40 characters)")
		os.Exit(2)
	}
	scanner := bufio.NewScanner(os.Stdin)
	// Room for a full-size event plus its line ending: "\n" alone, or "\r\n" from a
	// capture written on Windows. With only +1, a CRLF line holding a maximal event
	// was refused as over the limit while the same event with a bare LF was accepted.
	// A longer line still reaches NormalizeEVE, which refuses anything over the limit.
	scanner.Buffer(make([]byte, 4096), cybersecurity.MaxEVEBytes+2)
	out := json.NewEncoder(os.Stdout)
	var offset uint64
	for scanner.Scan() {
		offset++
		event, err := cybersecurity.NormalizeEVE(scanner.Bytes(), *source, offset, *rules, time.Now())
		if err != nil {
			fmt.Fprintf(os.Stderr, "invalid EVE event at line %d\n", offset)
			os.Exit(1)
		}
		if event != nil {
			if err := out.Encode(event); err != nil {
				fmt.Fprintln(os.Stderr, "output unavailable")
				os.Exit(1)
			}
		}
	}
	if scanner.Err() != nil {
		fmt.Fprintln(os.Stderr, "input unavailable or line limit exceeded")
		os.Exit(1)
	}
}
