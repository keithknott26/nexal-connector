package main

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"flag"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"nexal/connector/internal/config"
	"nexal/connector/internal/remoteinference"
)

// overflowCommand configures where this Mac's model server may send requests it cannot answer well: a
// serverless GPU and, separately, a cloud API. Nothing leaves this Mac until `overflow set --enabled=true` and
// the peers allowed to use each tier are listed. API keys are read from stdin into the Keychain and are never
// printed, put in config.json or passed on a command line.
func overflowCommand(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: nexal overflow status|set|set-key|clear-key|provision|deprovision|check  (see --help on each)")
	}
	action := args[0]
	f, path, err := flags("overflow " + action)
	if err != nil {
		return err
	}
	var (
		enabled                         = f.Bool("enabled", false, "turn overflow on or off")
		always                          = f.Bool("always", false, "send every request to the GPU tier")
		hard                            = f.String("hard-alias", "", "model name that asks for the GPU tier outright")
		maxWait                         = f.Int("max-wait-seconds", 0, "send to the GPU when the local queue would take longer than this")
		maxPrompt                       = f.Int("max-prompt-tokens", 0, "send to the GPU when the prompt is bigger than this")
		daily                           = f.Int("daily-limit", 0, "paid-tier requests per UTC day (0: no cap)")
		gpuName, gpuURL, gpuModel       = f.String("gpu-name", "gpu", "name shown to callers"), f.String("gpu-url", "", "https OpenAI-compatible base, e.g. https://api.runpod.ai/v2/<endpoint>/openai/v1"), f.String("gpu-model", "", "model id on the GPU endpoint")
		gpuFirst                        = f.Int("gpu-first-byte-seconds", 0, "seconds to wait for the GPU before trying the next tier (0: 90)")
		cloudName, cloudURL, cloudModel = f.String("cloud-name", "cloud", "name shown to callers"), f.String("cloud-url", "", "https OpenAI-compatible base"), f.String("cloud-model", "", "cloud model id")
		cloudFirst                      = f.Int("cloud-first-byte-seconds", 0, "seconds to wait for the cloud API (0: 90)")
		gpuPeers, cloudPeers            = f.String("gpu-peers", "", "comma-separated neXal IPs allowed to use the GPU tier, or *"), f.String("cloud-peers", "", "comma-separated neXal IPs allowed to use the cloud tier, or *")
		tierFlag                        = f.String("tier", "", "gpu or cloud (set-key and clear-key)")
		noGPU, noCloud                  = f.Bool("remove-gpu", false, "remove the GPU tier"), f.Bool("remove-cloud", false, "remove the cloud tier")
		preset                          = f.String("preset", "budget", "provision: budget (cheapest GPUs), standard, light or custom")
		pModel, pQuant                  = f.String("model", "", "provision: Hugging Face model id (preset custom)"), f.String("quantization", "", "provision: awq, gptq, ... (preset custom)")
		pGPUs                           = f.String("gpu-types", "", "provision: comma-separated RunPod GPU types in the order to try (preset custom)")
		pWorkers, pIdle                 = f.Int("max-workers", 1, "provision: most GPUs running at once (the cost cap)"), f.Int("idle-seconds", 0, "provision: seconds an idle GPU waits before it stops (0: 30)")
		recreate, forget                = f.Bool("recreate", false, "provision: replace the endpoint set up earlier"), f.Bool("forget", false, "deprovision: only drop the saved endpoint, without calling RunPod")
	)
	if err := parse(f, args[1:], path); err != nil {
		return err
	}
	set := map[string]bool{}
	f.Visit(func(x *flag.Flag) { set[x.Name] = true })

	switch action {
	case "provision", "deprovision", "check":
		return overflowRunPod(ctx, action, *path, runPodOptions{preset: *preset, model: *pModel, quantization: *pQuant, gpuTypes: splitList(*pGPUs),
			maxWorkers: *pWorkers, idleSeconds: *pIdle, recreate: *recreate, forget: *forget})
	}

	// Bad invocations are refused before the lock below is taken: taking it stops a running agent, and a
	// mistyped action or tier must not disconnect this Mac only to then fail with a usage error.
	switch action {
	case "status", "set":
	case "set-key", "clear-key":
		if *tierFlag != "gpu" && *tierFlag != "cloud" && *tierFlag != "hf" {
			return errors.New("usage: nexal overflow " + action + " --tier gpu|cloud|hf   (set-key reads the key from stdin; hf is a Hugging Face token)")
		}
	default:
		return errors.New("unknown overflow action; use status, set, set-key, clear-key, provision, deprovision or check")
	}

	// The running agent holds the configuration lock for its whole life, so taking it plainly failed with
	// "another connector process holds this configuration" whenever the Mac was connected. Reading needs no
	// lock; changing settings stops the agent (it reads these settings only at start, so it must restart anyway).
	if action != "status" {
		unlock, err := lockStoppingAgent(ctx, *path)
		if err != nil {
			return err
		}
		defer unlock()
	}
	c, err := config.Load(*path)
	if err != nil {
		return err
	}
	secrets, err := config.NewSecrets(*path, c)
	if err != nil {
		return err
	}
	switch action {
	case "status":
		return emit(overflowStatus(ctx, c, secrets))
	case "set-key", "clear-key":
		name := "overflow-" + *tierFlag
		if action == "clear-key" {
			if err := secrets.Delete(ctx, name); err != nil {
				return err
			}
			return emit(overflowStatus(ctx, c, secrets))
		}
		b, err := io.ReadAll(io.LimitReader(os.Stdin, 8192))
		if err != nil {
			return err
		}
		key := strings.TrimSpace(string(b))
		if len(key) < 16 || len(key) > 4096 || strings.ContainsAny(key, " \r\n\t") {
			return errors.New("the key must be 16-4096 characters with no spaces")
		}
		if err := secrets.Put(ctx, name, key); err != nil {
			return err
		}
		return emit(overflowStatus(ctx, c, secrets))
	case "set":
		o := config.OverflowConfig{}
		if c.Overflow != nil {
			o = *c.Overflow
		}
		if set["enabled"] {
			o.Enabled = *enabled
		}
		if set["always"] {
			o.Always = *always
		}
		if set["hard-alias"] {
			o.HardAlias = *hard
		}
		if set["max-wait-seconds"] {
			o.MaxWaitSeconds = *maxWait
		}
		if set["max-prompt-tokens"] {
			o.MaxPromptTokens = *maxPrompt
		}
		if set["daily-limit"] {
			o.DailyLimit = *daily
		}
		tier := func(cur *config.OverflowTier, name, url, model *string, first *int, pre string) *config.OverflowTier {
			if !(set[pre+"-name"] || set[pre+"-url"] || set[pre+"-model"] || set[pre+"-first-byte-seconds"]) {
				return cur
			}
			t := config.OverflowTier{}
			if cur != nil {
				t = *cur
			}
			if set[pre+"-name"] {
				t.Name = *name
			}
			if set[pre+"-url"] {
				t.BaseURL = *url
			}
			if set[pre+"-model"] {
				t.Model = *model
			}
			if set[pre+"-first-byte-seconds"] {
				t.FirstByteSeconds = *first
			}
			if t.Name == "" {
				t.Name = pre
			}
			return &t
		}
		o.GPU = tier(o.GPU, gpuName, gpuURL, gpuModel, gpuFirst, "gpu")
		o.Cloud = tier(o.Cloud, cloudName, cloudURL, cloudModel, cloudFirst, "cloud")
		if *noGPU {
			o.GPU = nil
		}
		if *noCloud {
			o.Cloud = nil
		}
		if set["gpu-peers"] {
			o.GPUPeers = splitList(*gpuPeers)
		}
		if set["cloud-peers"] {
			o.CloudPeers = splitList(*cloudPeers)
		}
		c.Overflow = &o
		if err := c.Validate(); err != nil {
			return err
		}
		if err := config.Save(*path, c); err != nil {
			return err
		}
		st := overflowStatus(ctx, c, secrets)
		st["appliesAt"] = "the next time the model server starts; a model already being served keeps its settings"
		return emit(st)
	}
	return errors.New("unknown overflow action; use status, set, set-key, clear-key, provision, deprovision or check")
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// overflowStatus is what Settings shows. It reports whether a key is stored, never the key.
func overflowStatus(ctx context.Context, c config.Config, secrets config.Secrets) map[string]any {
	has := func(name string) bool { v, err := secrets.Get(ctx, name); return err == nil && v != "" }
	o := c.Overflow
	if o == nil {
		o = &config.OverflowConfig{}
	}
	return map[string]any{"overflow": o, "gpuKeyStored": has("overflow-gpu"), "cloudKeyStored": has("overflow-cloud"),
		"hfKeyStored": has("overflow-hf"),
		"privacy":     "when on, a listed peer's prompt can leave your network for the GPU or cloud provider; callers see x-nexal-backend on every reply"}
}

// buildOverflow turns the saved settings into the router the model server uses; nil means off. A tier whose
// key is missing is left out rather than sent unauthenticated.
func buildOverflow(ctx context.Context, c config.Config, secrets config.Secrets) *remoteinference.Overflow {
	o := c.Overflow
	// A configured tier with its key is kept ready even while offloading is off here (Enabled false), so another Mac
	// that controls this one can switch it on for the model this Mac serves (remoteinference.Overflow.Apply).
	if o == nil {
		return nil
	}
	tier := func(t *config.OverflowTier, secret string) *remoteinference.Tier {
		if t == nil {
			return nil
		}
		key, err := secrets.Get(ctx, secret)
		if err != nil || key == "" {
			return nil
		}
		return &remoteinference.Tier{Name: t.Name, BaseURL: t.BaseURL, APIKey: key, Model: t.Model,
			FirstByte: time.Duration(t.FirstByteSeconds) * time.Second}
	}
	// A peer is matched against the host part of the request's RemoteAddr, which Go always prints in canonical
	// form. The settings accept any spelling net.ParseIP does ("FD7A::2", "fd7a:0:0::2", "::ffff:100.64.0.2"), so
	// each entry is stored the way the caller's address will be printed; otherwise it would never match.
	set := func(l []string) map[string]bool {
		m := map[string]bool{}
		for _, p := range l {
			if ip := net.ParseIP(p); ip != nil {
				p = ip.String()
			}
			m[p] = true
		}
		return m
	}
	ov := &remoteinference.Overflow{Enabled: o.Enabled, Always: o.Always, HardAlias: o.HardAlias, MaxWait: time.Duration(o.MaxWaitSeconds) * time.Second,
		MaxPrompt: o.MaxPromptTokens, DailyLimit: o.DailyLimit, GPUPeers: set(o.GPUPeers), CloudPeers: set(o.CloudPeers),
		GPU: tier(o.GPU, "overflow-gpu"), Cloud: tier(o.Cloud, "overflow-cloud")}
	if ov.GPU == nil && ov.Cloud == nil {
		return nil
	}
	return ov
}

// offloadBoxKey returns this Mac's X25519 key (kept in the Keychain as "offload-box", made on first use). Another Mac
// seals its GPU API key to the public half when this Mac has no GPU tier of its own (remoteinference.Seal).
func offloadBoxKey(ctx context.Context, s config.Secrets) func() (*ecdh.PrivateKey, error) {
	var once sync.Once
	var key *ecdh.PrivateKey
	var kerr error
	return func() (*ecdh.PrivateKey, error) {
		once.Do(func() {
			if v, err := s.Get(ctx, "offload-box"); err == nil && v != "" {
				if raw, err := base64.RawStdEncoding.DecodeString(v); err == nil {
					if k, err := ecdh.X25519().NewPrivateKey(raw); err == nil {
						key = k
						return
					}
				}
			}
			k, err := ecdh.X25519().GenerateKey(rand.Reader)
			if err == nil {
				err = s.Put(ctx, "offload-box", base64.RawStdEncoding.EncodeToString(k.Bytes()))
			}
			if err != nil {
				kerr = err
				return
			}
			key = k
		})
		return key, kerr
	}
}
