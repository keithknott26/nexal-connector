// nexal-validation-lab executes one enrolled validation lease using a separate
// lab credential. It never reads or changes the installed connector enrollment.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"nexal/connector/internal/client"
	"nexal/connector/internal/config"
	"nexal/connector/internal/cybersecurity"
	"os"
	"path/filepath"
	"time"
)

// maxLabConfigBytes bounds the lab configuration: a coordinator URL, a host ID
// and a token fit easily.
const maxLabConfigBytes = 64 << 10

func run() error {
	if len(os.Args) != 2 {
		return fmt.Errorf("usage: nexal-validation-lab PRIVATE_CONFIG_JSON")
	}
	path, err := filepath.Abs(os.Args[1])
	if err != nil {
		return err
	}
	// ReadPrivate re-checks the opened file against the inspected one, so a
	// file swapped for a symlink, FIFO or readable copy between the mode check
	// and the read is refused rather than read (os.ReadFile followed links and
	// had no size bound).
	data, err := config.ReadPrivate(path, maxLabConfigBytes)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return fmt.Errorf("configuration must be a private regular file (0600)")
	}
	var cfg struct {
		Coordinator string `json:"coordinator"`
		HostID      string `json:"hostId"`
		Token       string `json:"token"`
	}
	if err = json.Unmarshal(data, &cfg); err != nil {
		return fmt.Errorf("invalid configuration")
	}
	if cfg.Token == "" || !client.ValidID(cfg.HostID) {
		return fmt.Errorf("invalid lab enrollment")
	}
	// The URL is checked on its own so a malformed token is reported as the
	// enrollment problem it is: client.New refuses both, and blaming the
	// coordinator for a token with a space or line break sent the operator to
	// the wrong field. Neither message echoes the value.
	if config.ValidateURL(cfg.Coordinator, false) != nil {
		return fmt.Errorf("invalid coordinator")
	}
	api, err := client.New(cfg.Coordinator, cfg.Token, false)
	if err != nil {
		return fmt.Errorf("invalid lab enrollment")
	}
	directory, err := os.MkdirTemp("", "nexal-validation-lab-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(directory)
	ctx, cancel := context.WithTimeout(context.Background(), 130*time.Second)
	defer cancel()
	if err = api.ValidationTick(ctx, cfg.HostID, cybersecurity.Canary{Directory: directory}); err != nil {
		return fmt.Errorf("validation did not complete; inspect coordinator result")
	}
	fmt.Println("Validation poll completed; inspect the coordinator for the evidence-backed outcome.")
	return nil
}
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
