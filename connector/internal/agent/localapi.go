package agent

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"strings"
	"time"

	"nexal/connector/internal/config"
)

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func apiError(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": code}})
}

// readBody reads the already size-capped request body, answering the request
// itself when that fails. Only the cap being hit is "too large": a body that
// stalls into the server's read timeout or ends short of its Content-Length is
// a failed read, and calling it too large sends the caller looking for a size
// problem that does not exist.
func readBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	b, err := io.ReadAll(r.Body)
	if err == nil {
		return b, true
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		apiError(w, http.StatusRequestEntityTooLarge, "body_too_large")
	} else {
		apiError(w, http.StatusBadRequest, "body_read_failed")
	}
	return nil, false
}

func (a *Agent) Handler(adminToken string) (http.Handler, error) {
	if len(adminToken) < 32 || len(adminToken) > 4096 {
		return nil, errors.New("strong local admin token required")
	}
	expected := sha256.Sum256([]byte("Bearer " + adminToken))
	slots := make(chan struct{}, 16)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peer, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil || net.ParseIP(peer) == nil || !net.ParseIP(peer).IsLoopback() {
			apiError(w, http.StatusForbidden, "loopback_required")
			return
		}
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() || r.Header.Get("Origin") != "" {
			apiError(w, http.StatusForbidden, "local_nonbrowser_client_required")
			return
		}
		sum := sha256.Sum256([]byte(r.Header.Get("Authorization")))
		if subtle.ConstantTimeCompare(expected[:], sum[:]) != 1 {
			apiError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			apiError(w, http.StatusTooManyRequests, "request_limit")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		if r.URL.RawQuery != "" {
			apiError(w, http.StatusBadRequest, "query_not_allowed")
			return
		}
		if r.URL.Path == "/v1/policy" {
			switch r.Method {
			case http.MethodGet:
				if r.ContentLength != 0 {
					apiError(w, http.StatusBadRequest, "body_not_allowed")
					return
				}
				writeJSON(w, http.StatusOK, a.Snapshot().ResourcePolicy)
			case http.MethodPut:
				mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
				if err != nil || mediaType != "application/json" {
					apiError(w, http.StatusUnsupportedMediaType, "json_required")
					return
				}
				body, ok := readBody(w, r)
				if !ok {
					return
				}
				policy, err := config.DecodeResourcePolicy(body)
				if err != nil {
					apiError(w, http.StatusBadRequest, "invalid_resource_policy")
					return
				}
				if err = a.SetResourcePolicy(policy); err != nil {
					apiError(w, http.StatusInternalServerError, "policy_persistence_failed_host_paused")
					return
				}
				writeJSON(w, http.StatusOK, a.Snapshot().ResourcePolicy)
			default:
				w.Header().Set("Allow", "GET, PUT")
				apiError(w, http.StatusMethodNotAllowed, "method_not_allowed")
			}
			return
		}
		if strings.HasPrefix(r.URL.Path, "/v1/attempts") || strings.HasPrefix(r.URL.Path, "/v1/jobs") {
			// Presence of an Access header or a client-provided grant is not
			// authentication. Reject ALL incoming job requests until signature,
			// issuer/audience, replay and independent deployment verification
			// are implemented. The local admin secret never bypasses this.
			apiError(w, http.StatusForbidden, "verified_tunnel_dispatch_not_integrated")
			return
		}
		// /v1/status and /v1/peers are read-only; the Mac app polls /v1/peers to
		// list the other Macs. A wrong method on either is answered here, with the
		// Allow header a 405 must carry, rather than falling through to the
		// commands below and being reported as a command that does not exist.
		if r.URL.Path == "/v1/status" || r.URL.Path == "/v1/peers" {
			if r.Method != http.MethodGet {
				w.Header().Set("Allow", "GET")
				apiError(w, http.StatusMethodNotAllowed, "method_not_allowed")
				return
			}
			if r.ContentLength != 0 {
				apiError(w, http.StatusBadRequest, "body_not_allowed")
				return
			}
			if r.URL.Path == "/v1/peers" {
				writeJSON(w, http.StatusOK, a.PeersSnapshot())
				return
			}
			writeJSON(w, http.StatusOK, a.Snapshot())
			return
		}
		// Whether the path exists is settled before the method is judged: a path
		// this connector does not serve is 404 whatever the method, so a client
		// asking a connector older than itself for a newer read endpoint is told
		// the endpoint is missing, not that GET is the wrong way to ask for it.
		switch r.URL.Path {
		case "/v1/accept-jobs", "/v1/pause", "/v1/resume", "/v1/cancel",
			"/v1/share-while-active-on", "/v1/share-while-active-off":
		default:
			apiError(w, http.StatusNotFound, "not_found")
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			apiError(w, http.StatusMethodNotAllowed, "method_not_allowed")
			return
		}
		// Commands take no parameters. Empty body or exactly {} are accepted.
		b, ok := readBody(w, r)
		if !ok {
			return
		}
		trim := strings.TrimSpace(string(b))
		if trim != "" && trim != "{}" {
			apiError(w, http.StatusBadRequest, "invalid_command_body")
			return
		}
		switch r.URL.Path {
		case "/v1/accept-jobs":
			err = a.AcceptJobsNow()
			if err != nil {
				apiError(w, http.StatusConflict, "manual_acceptance_unavailable")
				return
			}
		case "/v1/pause":
			err = a.SetPaused(true)
		case "/v1/resume":
			err = a.SetPaused(false)
		case "/v1/cancel":
			a.Cancel()
		case "/v1/share-while-active-on":
			err = a.SetShareWhileActive(true)
		case "/v1/share-while-active-off":
			err = a.SetShareWhileActive(false)
		}
		if err != nil {
			apiError(w, http.StatusInternalServerError, "policy_persistence_failed")
			return
		}
		writeJSON(w, http.StatusOK, a.Snapshot())
	}), nil
}

func (a *Agent) Serve(ctx context.Context, adminToken string) error {
	a.mu.Lock()
	listen := a.cfg.Listen
	a.mu.Unlock()
	if err := config.ValidateListen(listen); err != nil {
		return err
	}
	handler, err := a.Handler(adminToken)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return errors.New("local API unavailable; another connector may be running")
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second,
		WriteTimeout: 5 * time.Second, IdleTimeout: 15 * time.Second, MaxHeaderBytes: 8 << 10,
		BaseContext: func(net.Listener) context.Context { return ctx }}
	stopped := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			stopCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if err := server.Shutdown(stopCtx); err != nil {
				// A refused graceful shutdown means a handler is still running
				// past the 3 s budget; the process exits regardless.
				a.logger.Warn("local API shutdown incomplete", "error", errorText(err))
			}
		case <-stopped:
		}
	}()
	err = server.Serve(ln)
	close(stopped)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	if err != nil {
		// The returned error is fixed so nothing about the listener leaks to the
		// caller; the log keeps the sanitized reason for the operator.
		a.logger.Error("local API stopped unexpectedly", "error", errorText(err))
		return errors.New("local API stopped unexpectedly")
	}
	return nil
}
