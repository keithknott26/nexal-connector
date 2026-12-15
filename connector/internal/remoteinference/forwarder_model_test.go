package remoteinference

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A pool's server lists nothing for a model loaded from a folder; the forwarder lists the model itself and
// passes requests that name it on as "default_model".
func TestForwarderNamesThePoolModel(t *testing.T) {
	var got string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = string(b)
		_, _ = io.WriteString(w, "ok")
	}))
	defer up.Close()
	addr := freeAddr(t)
	f, err := NewForwarder(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.SetUpstream(strings.TrimPrefix(up.URL, "http://"), "")
	f.SetModel("qwen3-4b-q4")
	if code, body := get(t, "http://"+addr+"/v1/models"); code != 200 || !strings.Contains(body, `"id":"qwen3-4b-q4"`) {
		t.Fatalf("models: %d %s", code, body)
	}
	post := func(body string) {
		resp, err := http.Post("http://"+addr+"/v1/chat/completions", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	post(`{"model":"qwen3-4b-q4","messages":[]}`)
	if !strings.Contains(got, `"model":"default_model"`) || !strings.Contains(got, `"messages":[]`) {
		t.Fatalf("not renamed: %s", got)
	}
	post(`{"model":"other","messages":[]}`)
	if got != `{"model":"other","messages":[]}` {
		t.Fatalf("other name changed: %s", got)
	}
}

// A body too large to rewrite is passed on whole, not cut off at the size limit.
func TestRenameModelPassesAnOversizedBodyWhole(t *testing.T) {
	old := renameModelLimit
	renameModelLimit = 32
	defer func() { renameModelLimit = old }()
	body := `{"model":"qwen3-4b-q4","messages":[{"role":"user","content":"` + strings.Repeat("x", 200) + `"}]}`
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	renameModel(r, "qwen3-4b-q4")
	got, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != body {
		t.Fatalf("oversized body changed: %d bytes of %d: %s", len(got), len(body), got)
	}
	if r.ContentLength != int64(len(body)) {
		t.Fatalf("content length %d, want %d", r.ContentLength, len(body))
	}
	if err := r.Body.Close(); err != nil {
		t.Fatal(err)
	}
}

// A body that is not a JSON object, or whose "model" is missing or not a string, passes on byte for byte
// with its length set; a renamed body gets the length of the rewritten bytes and drops chunked encoding.
func TestRenameModelLeavesOtherBodiesAndFixesLength(t *testing.T) {
	for _, body := range []string{
		`not json`,
		`["qwen3-4b-q4"]`,
		`{"messages":[]}`,
		`{"model":7}`,
		`{"model":null}`,
		``,
	} {
		r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
		renameModel(r, "qwen3-4b-q4")
		got, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != body || r.ContentLength != int64(len(body)) {
			t.Fatalf("%q: became %q (length %d)", body, got, r.ContentLength)
		}
	}

	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"qwen3-4b-q4"}`))
	r.Header.Set("Transfer-Encoding", "chunked")
	renameModel(r, "qwen3-4b-q4")
	got, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `{"model":"default_model"}` {
		t.Fatalf("renamed body %q", got)
	}
	if r.ContentLength != int64(len(got)) || r.Header.Get("Transfer-Encoding") != "" {
		t.Fatalf("length %d for %d bytes, transfer-encoding %q", r.ContentLength, len(got), r.Header.Get("Transfer-Encoding"))
	}
}
