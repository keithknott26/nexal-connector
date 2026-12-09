package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"

	"nexal/connector/internal/inference"
)

// "Simple mode" one-click runtime:
//
//	nexal inference setup [--json]
//	nexal inference serve <model-id> [--host IP] [--port N]
//
// setup creates a private Python environment with the pinned MLX packages (pip, binary wheels only).
// serve verifies the installed model's files and runs mlx_lm's OpenAI-compatible server on one specific
// address (never all interfaces) until it is stopped. Neither starts anything on its own.

func inferenceSetup(ctx context.Context, args []string) error {
	var asJSON *bool
	_, _, path, err := parseModelArgs("setup", args, false, func(f *flag.FlagSet) {
		asJSON = f.Bool("json", false, "print newline-delimited JSON events")
	})
	if err != nil {
		return err
	}
	enc := json.NewEncoder(os.Stdout)
	s := &inference.RuntimeSetup{
		InferenceDir: inferenceDirOf(*path), GOOS: runtime.GOOS, GOARCH: runtime.GOARCH,
		Emit: func(ev any) {
			if *asJSON {
				_ = enc.Encode(ev)
				return
			}
			if e, ok := ev.(inference.SetupEvent); ok && e.Message != "" {
				writeLine(os.Stdout, "%s", e.Message)
			}
		},
	}
	if err := s.Setup(ctx); err != nil {
		return coded(err)
	}
	if !*asJSON {
		writeLine(os.Stdout, "The AI runtime is ready.")
	}
	return nil
}

// addrList is a repeatable string flag (--also-listen A --also-listen B).
type addrList []string

func (a *addrList) String() string     { return strings.Join(*a, ",") }
func (a *addrList) Set(v string) error { *a = append(*a, v); return nil }

func inferenceServe(ctx context.Context, args []string) error {
	var host *string
	var port *int
	var asJSON, storageHost *bool
	var also addrList
	id, _, path, err := parseModelArgs("serve", args, true, func(f *flag.FlagSet) {
		host = f.String("host", "127.0.0.1", "the IP address the model server binds (this Mac's neXal address to share with your other Macs)")
		port = f.Int("port", inference.DefaultServePort, "TCP port")
		f.Var(&also, "also-listen", "another IP address of this Mac to answer on, on the same port (repeatable): its neXal or LAN address; \"auto\" = all of them")
		storageHost = f.Bool("storage-host", true, "while serving, let the neXal storage host reach this model (TCP 8001-8099, closed again when it stops)")
		asJSON = f.Bool("json", false, "also print {\"event\":\"listening\",\"urls\":[...]} once every address answers: neXal first, then LAN, then loopback")
	})
	if err != nil {
		return err
	}
	infDir := inferenceDirOf(*path)
	name, argv, env, serr := inference.ServeCommand(infDir, id, *host, *port)
	if serr != nil {
		return coded(serr)
	}
	// "auto": every neXal and LAN address this Mac has right now. One that cannot be used is skipped, not fatal.
	auto := false
	var named []string
	for _, a := range also {
		if a == inference.AutoListen {
			auto = true
			mesh, lan := inference.ShareAddresses()
			named = append(append(named, mesh...), lan...)
			continue
		}
		named = append(named, a)
	}
	extra, aerr := inference.ValidateAlsoListen(*host, named)
	if aerr != nil {
		return coded(aerr)
	}
	// Refuse damaged files before anything reads them.
	res, verr := inference.CheckModel(ctx, infDir, id, false)
	if verr != nil {
		return coded(verr)
	}
	if !res.OK {
		return &codedError{code: "model_damaged", err: errors.New("the model files changed since install; run `nexal inference verify " + id + "` and install it again")}
	}
	if left := inference.ReapOrphanServeServers(infDir); len(left) > 0 {
		writeLine(os.Stdout, "Stopped %d model server(s) left over from an earlier run", len(left))
	}
	cmd := exec.CommandContext(ctx, name, argv...)
	cmd.Env = env
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	// Each extra address relays to the server, so one server answers on loopback, the neXal network and the LAN.
	target := net.JoinHostPort(*host, strconv.Itoa(*port))
	var opened []string
	for _, a := range extra {
		if _, err := inference.Relay(ctx, net.JoinHostPort(a, strconv.Itoa(*port)), target); err != nil {
			if auto {
				fmt.Fprintf(os.Stderr, "not answering on %s:%d: %v\n", a, *port, err)
				continue
			}
			return &codedError{code: "port_in_use", err: fmt.Errorf("cannot answer on %s:%d: %w", a, *port, err)}
		}
		opened = append(opened, a)
	}
	writeLine(os.Stdout, "Serving %s on http://%s:%d/v1 (OpenAI-compatible; no sign-in, so only share it on a network you trust)", id, *host, *port)
	// The storage-host lease comes first: its answer carries this Mac's network name, listed before the addresses.
	dnsName := ""
	if *storageHost {
		stop, name := storageHostLease(ctx, *path, os.Stdout)
		defer stop()
		dnsName = name
	}
	urls := []string{}
	if dnsName != "" && meshOpened(opened) {
		u := "http://" + net.JoinHostPort(dnsName, strconv.Itoa(*port)) + "/v1"
		urls = append(urls, u)
		writeLine(os.Stdout, "Also answering on %s", u)
	}
	for _, a := range opened {
		u := "http://" + net.JoinHostPort(a, strconv.Itoa(*port)) + "/v1"
		urls = append(urls, u)
		writeLine(os.Stdout, "Also answering on %s", u)
	}
	urls = append(urls, "http://"+target+"/v1")
	if *asJSON {
		b, _ := json.Marshal(map[string]any{"event": "listening", "urls": urls})
		writeLine(os.Stdout, "%s", b)
	}
	if err := cmd.Run(); err != nil && ctx.Err() == nil {
		return &codedError{code: "server_stopped", err: fmt.Errorf("the model server stopped: %w", err)}
	}
	return nil
}

// inferenceRemoteTest is `nexal inference remote-test <endpoint> [--json]`: it measures a model served by
// another Mac (reachability, time to first token, tokens per second) and checks it can answer a simple
// question. The endpoint must be a neXal mesh address or loopback.
func inferenceRemoteTest(ctx context.Context, args []string) error {
	var asJSON *bool
	var calls *int
	endpoint, _, _, err := parseModelArgs("remote-test", args, true, func(f *flag.FlagSet) {
		asJSON = f.Bool("json", false, "print the result as one JSON document")
		calls = f.Int("calls", 0, "measure generation speed over this many calls in a row (2-60) instead of one test")
	})
	if err != nil {
		return err
	}
	if *calls != 0 {
		sw, err := inference.RemoteSweep(ctx, endpoint, *calls, nil, nil)
		if err != nil {
			return &codedError{code: "remote_test_failed", err: err}
		}
		if *asJSON {
			return json.NewEncoder(os.Stdout).Encode(sw)
		}
		writeLine(os.Stdout, "%s (%s)", sw.Endpoint, sw.Model)
		for _, x := range sw.Samples {
			if !x.OK {
				writeLine(os.Stdout, "  %2d  failed: %s", x.Call, x.Error)
				continue
			}
			writeLine(os.Stdout, "  %2d  %6.1f tokens/s  %s", x.Call, x.TokensPerSec, speedBar(x.TokensPerSec))
		}
		return nil
	}
	res, err := inference.RemoteTest(ctx, endpoint, nil)
	if err != nil {
		return &codedError{code: "remote_test_failed", err: err}
	}
	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(res)
	}
	writeLine(os.Stdout, "%s (%s)", res.Endpoint, res.Model)
	writeLine(os.Stdout, "  reachable:    %.0f ms", res.ReachableMs)
	writeLine(os.Stdout, "  first token:  %.0f ms", res.FirstTokenMs)
	writeLine(os.Stdout, "  speed:        %.1f tokens/s (%d tokens in %.1f s)", res.TokensPerSec, res.Tokens, res.TotalMs/1000)
	ok := "no - the model did not answer 17 + 25 correctly"
	if res.CapabilityOK {
		ok = "yes - answered 17 + 25 correctly"
	}
	writeLine(os.Stdout, "  capability:   %s", ok)
	return nil
}

// speedBarWidth is the longest bar speedBar draws: 120 tokens/s at one mark per two.
const speedBarWidth = 60

// speedBar draws one sweep call's speed as a row of marks, one per two tokens/s. The speed is tokens over the
// time between the first and last one read, so an answer that arrives all at once (a relay or tier that
// buffers it) measures as millions of tokens/s; the bar stops at speedBarWidth and ends in "+" instead of
// filling the terminal with a mark for each. A speed that is not a positive number draws nothing.
func speedBar(tokensPerSec float64) string {
	if !(tokensPerSec > 0) {
		return ""
	}
	if tokensPerSec/2 > speedBarWidth {
		return strings.Repeat("#", speedBarWidth) + "+"
	}
	return strings.Repeat("#", int(tokensPerSec/2))
}

// meshOpened reports whether one of the addresses answering is this Mac's neXal (100.64.0.0/10) address: the
// network name resolves to it, so the name is only listed when that address really answers.
func meshOpened(addrs []string) bool {
	_, mesh, _ := net.ParseCIDR("100.64.0.0/10")
	for _, a := range addrs {
		if ip := net.ParseIP(a); ip != nil && mesh.Contains(ip) {
			return true
		}
	}
	return false
}
