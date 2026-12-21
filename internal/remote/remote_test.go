package remote

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type seen struct {
	mu   sync.Mutex
	path string
	hdr  http.Header
	body map[string]any
}

func upstream(t *testing.T, h func(w http.ResponseWriter, r *http.Request)) (*httptest.Server, *seen) {
	t.Helper()
	got := &seen{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.mu.Lock()
		got.path, got.hdr = r.URL.Path, r.Header.Clone()
		_ = json.NewDecoder(r.Body).Decode(&got.body)
		got.mu.Unlock()
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, got
}

func newServer(t *testing.T, base string, mutate ...func(*Config)) http.Handler {
	t.Helper()
	cfg := Config{Listen: "127.0.0.1:1", Name: "big", BaseURL: base + "/v1", Model: "Upstream-7B", APIKey: "sk-secret", Parallel: 1,
		Logf: func(string, ...any) {}}
	for _, m := range mutate {
		m(&cfg)
	}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return s.Handler()
}

func post(h http.Handler, path, body string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestForwardRewritesModelAndAddsKey(t *testing.T) {
	up, got := upstream(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Upstream-Internal", "1")
		io.WriteString(w, `{"model":"Upstream-7B","choices":[{"message":{"content":"hi"}}]}`)
	})
	h := newServer(t, up.URL)
	rec := post(h, "/v1/chat/completions", `{"model":"big","messages":[{"role":"user","content":"x"}],"temperature":0.2}`,
		map[string]string{"Authorization": "Bearer client-key", "X-Session-Affinity": "abc", "X-Viiwork-Forwarded": "1"})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"hi"`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), `"model":"big"`) || strings.Contains(rec.Body.String(), "Upstream-7B") {
		t.Errorf("reply model not renamed: %s", rec.Body)
	}
	if rec.Header().Get("X-Upstream-Internal") != "" {
		t.Error("an upstream header other than content type reached the client")
	}
	if got.path != "/v1/chat/completions" {
		t.Errorf("upstream path %q", got.path)
	}
	if got.body["model"] != "Upstream-7B" || got.body["temperature"] != 0.2 {
		t.Errorf("upstream body %v", got.body)
	}
	if a := got.hdr.Get("Authorization"); a != "Bearer sk-secret" {
		t.Errorf("Authorization = %q, want the upstream key, not the client's", a)
	}
	for _, k := range []string{"X-Session-Affinity", "X-Viiwork-Forwarded"} {
		if got.hdr.Get(k) != "" {
			t.Errorf("%s leaked to the upstream", k)
		}
	}
}

func TestNoKeyNoAuthorization(t *testing.T) {
	up, got := upstream(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{}`) })
	h := newServer(t, up.URL, func(c *Config) { c.APIKey = "" })
	post(h, "/v1/chat/completions", `{"model":"big"}`, map[string]string{"Authorization": "Bearer client-key"})
	if a := got.hdr.Get("Authorization"); a != "" {
		t.Errorf("Authorization = %q, want none", a)
	}
}

func TestUpstreamStatusRelayed(t *testing.T) {
	up, _ := upstream(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "7")
		http.Error(w, `{"error":"busy"}`, http.StatusTooManyRequests)
	})
	rec := post(newServer(t, up.URL), "/v1/chat/completions", `{"model":"big"}`, nil)
	if rec.Code != 429 || rec.Header().Get("Retry-After") != "7" {
		t.Fatalf("%d, Retry-After %q", rec.Code, rec.Header().Get("Retry-After"))
	}
}

func TestBadBody(t *testing.T) {
	up, _ := upstream(t, func(w http.ResponseWriter, r *http.Request) { t.Error("upstream reached") })
	if rec := post(newServer(t, up.URL), "/v1/chat/completions", `[1,2]`, nil); rec.Code != 400 {
		t.Fatalf("%d", rec.Code)
	}
}

func TestUnreachableIs502(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close()
	rec := post(newServer(t, "http://"+addr), "/v1/chat/completions", `{"model":"big"}`, nil)
	if rec.Code != http.StatusBadGateway || strings.Contains(rec.Body.String(), "sk-secret") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

func TestSlotsFullIs429(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan struct{})
	var once sync.Once
	up, _ := upstream(t, func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(entered) })
		<-release
		io.WriteString(w, `{}`)
	})
	h := newServer(t, up.URL)
	done := make(chan int)
	go func() { done <- post(h, "/v1/chat/completions", `{"model":"big"}`, nil).Code }()
	<-entered
	if rec := post(h, "/v1/chat/completions", `{"model":"big"}`, nil); rec.Code != 429 {
		t.Errorf("second request with one slot: %d, want 429", rec.Code)
	}
	close(release)
	if c := <-done; c != 200 {
		t.Errorf("first request: %d", c)
	}
	if rec := post(h, "/v1/chat/completions", `{"model":"big"}`, nil); rec.Code != 200 {
		t.Errorf("slot not released: %d", rec.Code)
	}
}

// A stream must reach the client chunk by chunk, not when it ends.
func TestStreamIsLive(t *testing.T) {
	second := make(chan struct{})
	up, _ := upstream(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"n\":1,\"model\":\"m\"}\n\n")
		w.(http.Flusher).Flush()
		<-second
		io.WriteString(w, "data: [DONE]\n\n")
	})
	s, err := New(Config{Listen: "127.0.0.1:1", Name: "big", BaseURL: up.URL + "/v1", Model: "m", Logf: func(string, ...any) {}})
	if err != nil {
		t.Fatal(err)
	}
	front := httptest.NewServer(s.Handler())
	defer front.Close()
	resp, err := http.Post(front.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{"model":"big","stream":true}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Errorf("content type %q", ct)
	}
	rd := bufio.NewReader(resp.Body)
	lineCh := make(chan string, 1)
	go func() { l, _ := rd.ReadString('\n'); lineCh <- l }()
	select {
	case l := <-lineCh:
		if !strings.Contains(l, `"n":1`) || !strings.Contains(l, `"model":"big"`) {
			t.Errorf("first line %q", l)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("first chunk not relayed before the stream ended")
	}
	close(second)
	rest, _ := io.ReadAll(rd)
	if !strings.Contains(string(rest), "[DONE]") {
		t.Errorf("rest %q", rest)
	}
}

func TestHealthAndModels(t *testing.T) {
	h := newServer(t, "http://127.0.0.1:9")
	for path, want := range map[string]string{"/health": `"ok"`, "/v1/models": `"big"`} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
}

func TestNewRefuses(t *testing.T) {
	ok := Config{Listen: "127.0.0.1:1", Name: "a", BaseURL: "https://h/v1", Model: "m"}
	for name, mut := range map[string]func(*Config){
		"public bind": func(c *Config) { c.Listen = "0.0.0.0:1" },
		"ftp":         func(c *Config) { c.BaseURL = "ftp://h/v1" },
		"no host":     func(c *Config) { c.BaseURL = "https:///v1" },
		"userinfo":    func(c *Config) { c.BaseURL = "https://u:p@h/v1" },
		"query":       func(c *Config) { c.BaseURL = "https://h/v1?key=x" },
		"no model":    func(c *Config) { c.Model = "" },
	} {
		c := ok
		mut(&c)
		if _, err := New(c); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := New(ok); err != nil {
		t.Error(err)
	}
}
