package remoteinference

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"sync"
	"time"
)

// Forwarder answers on a Mac's neXal address and passes each request to whichever local server is
// current. The servers listen on loopback (a Mac cannot connect to its own neXal address, so it could not
// otherwise tell that they answer), and the pool swaps the server behind this one address as Macs join and
// leave without the address, or anyone using it, changing.
type Forwarder struct {
	ln    net.Listener
	srv   *http.Server
	addrs []string // every host:port this answers on, the main address first

	mu       sync.Mutex
	upstream string // host:port of the current server; "" while there is none
	notice   string // what to tell callers while there is none
	inflight int
	last     time.Time // the last request start or response byte
	model    string    // see SetModel
	overflow *Overflow // nil: everything goes to the local server
	meter    *Meter    // nil: throughput is not measured
}

// SetMeter makes the forwarder count the tokens it returns (see Meter).
func (f *Forwarder) SetMeter(m *Meter) {
	f.mu.Lock()
	f.meter = m
	f.mu.Unlock()
}

// SetOverflow lets the forwarder send some requests to a serverless GPU or cloud tier (see Overflow).
func (f *Forwarder) SetOverflow(o *Overflow) {
	f.mu.Lock()
	f.overflow = o
	f.mu.Unlock()
}

// SetModel makes the forwarder answer /v1/models itself with this model id, and pass a request that names it to
// the server as "default_model". The pool's mlx_lm server lists nothing for a model loaded from a local folder
// (an empty /v1/models), so callers could not find the model; a single serve gets the same from serveShim.
func (f *Forwarder) SetModel(id string) {
	f.mu.Lock()
	f.model = id
	f.mu.Unlock()
}

// NewForwarder starts listening on listen (ip:port), and on each alsoListen address. Loopback is added by
// the pool so this Mac can reach its own endpoint (it cannot connect to its own neXal address). Until
// SetUpstream is called every request gets a 503.
func NewForwarder(listen string, alsoListen ...string) (*Forwarder, error) {
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return nil, err
	}
	lns := []net.Listener{ln}
	for _, a := range alsoListen {
		if a == listen {
			continue // the same address twice (a Mac whose neXal address is loopback in tests)
		}
		extra, err := net.Listen("tcp", a)
		if err != nil {
			for _, l := range lns {
				_ = l.Close()
			}
			return nil, err
		}
		lns = append(lns, extra)
	}
	f := &Forwarder{ln: ln, last: time.Now(), notice: "The model is starting."}
	for _, l := range lns {
		f.addrs = append(f.addrs, l.Addr().String())
	}
	f.srv = &http.Server{Handler: f}
	for _, l := range lns {
		go func(l net.Listener) { _ = f.srv.Serve(l) }(l)
	}
	return f, nil
}

// SetUpstream points the forwarder at a server on hostPort; "" stops forwarding and notice is what callers are told.
func (f *Forwarder) SetUpstream(hostPort, notice string) {
	f.mu.Lock()
	f.upstream, f.notice = hostPort, notice
	f.last = time.Now()
	f.mu.Unlock()
}

// Busy is the number of requests in flight and how long since any of them moved a byte.
func (f *Forwarder) Busy() (inflight int, quiet time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.inflight, time.Since(f.last)
}

// Endpoints is every URL the forwarder answers on: the main (neXal) address, then LAN addresses, then
// loopback (which only works on this Mac).
func (f *Forwarder) Endpoints() []string {
	var main, lan, loop []string
	for i, a := range f.addrs {
		u := "http://" + a + "/v1"
		host, _, _ := net.SplitHostPort(a)
		switch ip := net.ParseIP(host); {
		case i == 0:
			main = append(main, u)
		case ip != nil && ip.IsLoopback():
			loop = append(loop, u)
		default:
			lan = append(lan, u)
		}
	}
	return append(append(main, lan...), loop...)
}

// Close stops listening and drops open connections.
func (f *Forwarder) Close() { _ = f.srv.Close() }

func (f *Forwarder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	up, notice, model, ov, busy, meter := f.upstream, f.notice, f.model, f.overflow, f.inflight, f.meter
	f.mu.Unlock()
	if ov != nil && ov.Serve(w, r, busy) {
		return
	}
	if up == "" {
		fail(w, http.StatusServiceUnavailable, notice)
		return
	}
	if model != "" {
		if r.Method == http.MethodGet && (r.URL.Path == "/v1/models" || r.URL.Path == "/models") {
			w.Header().Set("content-type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": []any{
				map[string]any{"id": model, "object": "model", "created": time.Now().Unix(), "owned_by": "nexal"}}})
			return
		}
		if r.Method == http.MethodPost && r.Body != nil {
			renameModel(r, model)
		}
	}
	f.mu.Lock()
	f.inflight++
	f.last = time.Now()
	f.mu.Unlock()
	began := time.Now()
	defer func() {
		f.mu.Lock()
		f.inflight--
		f.last = time.Now()
		f.mu.Unlock()
		if ov != nil {
			ov.Observe(time.Since(began))
		}
	}()
	rp := &httputil.ReverseProxy{
		// Rewrite, not the deprecated Director: it also drops any X-Forwarded-*
		// headers the caller sent and adds none, so the model server never sees
		// a client-chosen or peer address it has no use for.
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme, pr.Out.URL.Host = "http", up
			pr.Out.Host = up
		},
		FlushInterval: -1, // stream tokens as they arrive
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			fail(w, http.StatusBadGateway, "The model stopped answering. If the pool lost a Mac it is restarting on the remaining Macs; try again in a minute.")
		},
	}
	aw := &activityWriter{ResponseWriter: w, f: f, meter: meter}
	rp.ServeHTTP(aw, r)
	aw.finish()
}

// activityWriter notes every response byte so the pool can tell a long answer from a stuck one.
type activityWriter struct {
	http.ResponseWriter
	f      *Forwarder
	meter  *Meter // nil: not measured
	status int
	tally  tally
}

func (a *activityWriter) WriteHeader(code int) {
	a.status = code
	a.ResponseWriter.WriteHeader(code)
}

func (a *activityWriter) Write(p []byte) (int, error) {
	a.f.mu.Lock()
	a.f.last = time.Now()
	a.f.mu.Unlock()
	if a.meter != nil && a.status < 400 { // an error body is not an answer
		a.meter.Add(Local, a.tally.feed(p, a.ResponseWriter.Header()))
	}
	return a.ResponseWriter.Write(p)
}

// finish counts the request once its answer has been returned (not one that failed).
func (a *activityWriter) finish() {
	if a.meter != nil && a.tally.size > 0 && a.status < 400 {
		a.meter.Done(Local, a.tally.finish(a.ResponseWriter.Header()), "")
	}
}
func (a *activityWriter) Flush() {
	if fl, ok := a.ResponseWriter.(http.Flusher); ok {
		fl.Flush()
	}
}

func fail(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("content-type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": msg, "type": "pool_unavailable"}})
}

// renameModelLimit is the largest body renameModel reads into memory to rewrite.
var renameModelLimit = 64 << 20

// renameModel rewrites a JSON body's "model": "<id>" to "default_model", the name the pool's server answers to.
// Anything else (another name, a body that is not JSON, one over 64 MB) passes unchanged.
func renameModel(r *http.Request, id string) {
	orig := r.Body
	body, err := io.ReadAll(io.LimitReader(orig, int64(renameModelLimit)+1))
	if err == nil && len(body) > renameModelLimit {
		// Too large to rewrite. Only the first part was read, so pass that on followed by the rest
		// still unread; the length headers already describe the whole body and stay as they are.
		r.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(body), orig), orig}
		return
	}
	_ = orig.Close()
	restore := func(b []byte) {
		r.Body = io.NopCloser(bytes.NewReader(b))
		r.ContentLength = int64(len(b))
		r.Header.Del("Transfer-Encoding")
	}
	if err != nil {
		restore(body)
		return
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(body, &m) != nil {
		restore(body)
		return
	}
	var name string
	if json.Unmarshal(m["model"], &name) != nil || name != id {
		restore(body)
		return
	}
	m["model"] = json.RawMessage(`"default_model"`)
	out, err := json.Marshal(m)
	if err != nil {
		restore(body)
		return
	}
	restore(out)
}
