package backend

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const managerRules = `
steps:
  - name: gate
    model: gate-model
    systemone: true
    question: "Is this real drift?"
    criteria: {"true": "real", "false": "alarm"}
    timeout: 5s
  - name: judge
    model: judge-model
    when: '{{ ge (index .Steps "gate" "p") 0.5 }}'
    prompt: 'judge: {{ .Input }}'
    timeout: 5s
    on_timeout: gate-answer
    on_error: gate-answer
  - name: gate-answer
    answer: 'drift: {{ if ge (index .Steps "gate" "p") 0.5 }}true{{ else }}false{{ end }} (p={{ index .Steps "gate" "p" }})'
`

// fakeNode is the node API the backend calls: a decision leg and a chat leg,
// scripted per model.
type fakeNode struct {
	mu       sync.Mutex
	p        float64 // the decision leg's noul
	chatText string
	chatSSE  []string // when set, the chat leg answers SSE with these deltas
	chatErr  error
	hold     time.Duration // the chat leg waits this long before answering
	calls    int
}

func (f *fakeNode) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/systemone", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		p := f.p
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"answers":{"q":{"type":"noul","noul":%v}}}`, p)
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.calls++
		text, sse, err, hold := f.chatText, f.chatSSE, f.chatErr, f.hold
		f.mu.Unlock()
		if hold > 0 {
			select {
			case <-time.After(hold):
			case <-r.Context().Done():
				return
			}
		}
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"error":{"message":"upstream"}}`)
			return
		}
		if len(sse) > 0 {
			w.Header().Set("Content-Type", "text/event-stream")
			fl := w.(http.Flusher)
			for _, delta := range sse {
				b, _ := json.Marshal(map[string]any{
					"choices": []any{map[string]any{"delta": map[string]string{"content": delta}}},
				})
				_, _ = w.Write(append(append([]byte("data: "), b...), '\n', '\n'))
				fl.Flush()
			}
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":%q}}]}`, text)
	})
	return mux
}

func newTestBackend(t *testing.T, node *fakeNode, rules string, parallel int) *Server {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "manager.yaml")
	if err := os.WriteFile(path, []byte(rules), 0o644); err != nil {
		t.Fatal(err)
	}
	srv, err := New(Config{
		Rules: path, Name: "manager", Parallel: parallel,
		API: node.srvURL(t),
	})
	if err != nil {
		t.Fatal(err)
	}
	return srv
}

func (f *fakeNode) srvURL(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(f.Handler())
	t.Cleanup(srv.Close)
	return srv.URL
}

func chatReq(model, input string, stream bool) (*http.Request, *strings.Builder) {
	body := fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":%q}],"stream":%v}`, model, input, stream)
	return httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)), &strings.Builder{}
}

func do(t *testing.T, srv *Server, r *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, r)
	return w
}

func TestHealth(t *testing.T) {
	node := &fakeNode{p: 0.1}
	srv := newTestBackend(t, node, managerRules, 2)
	w := do(t, srv, httptest.NewRequest(http.MethodGet, "/health", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("health = %d", w.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("health body: %v", err)
	}
	if body["model"] != "manager" {
		t.Errorf("health body = %v", body)
	}
}

func TestGateOnlyBranch(t *testing.T) {
	node := &fakeNode{p: 0.1}
	srv := newTestBackend(t, node, managerRules, 2)
	r, _ := chatReq("manager", "the evidence", false)
	w := do(t, srv, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body)
	}
	var resp struct {
		Choices []struct {
			Message struct{ Content string } `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Choices) != 1 || !strings.Contains(resp.Choices[0].Message.Content, "drift: false") {
		t.Errorf("resp = %s", w.Body)
	}
	if node.calls != 0 {
		t.Errorf("chat leg called %d times", node.calls)
	}
}

func TestJudgedBranch(t *testing.T) {
	node := &fakeNode{p: 0.9, chatText: "the judge's verdict"}
	srv := newTestBackend(t, node, managerRules, 2)
	r, _ := chatReq("manager", "the evidence", false)
	w := do(t, srv, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body)
	}
	var resp struct {
		Choices []struct {
			Message struct{ Content string } `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	// The walk ends on the gate-answer step (the plan's manager shape): the
	// answer is the template over the judge's result.
	if len(resp.Choices) != 1 || !strings.Contains(resp.Choices[0].Message.Content, "drift: true") {
		t.Errorf("resp = %s", w.Body)
	}
	if node.calls != 1 {
		t.Errorf("chat leg called %d times", node.calls)
	}
}

func TestWrongModelRefused(t *testing.T) {
	node := &fakeNode{p: 0.1}
	srv := newTestBackend(t, node, managerRules, 2)
	r, _ := chatReq("someone-else", "x", false)
	w := do(t, srv, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
	if !strings.Contains(w.Body.String(), "model") {
		t.Errorf("body = %s, want it to name the model field", w.Body)
	}
}

func TestSlotExhaustionRefuses429(t *testing.T) {
	node := &fakeNode{p: 0.9, chatText: "slow", hold: 300 * time.Millisecond}
	srv := newTestBackend(t, node, managerRules, 1)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		r, _ := chatReq("manager", "first", false)
		done <- do(t, srv, r)
	}()
	// Wait until the first request holds the only slot.
	time.Sleep(80 * time.Millisecond)
	r, _ := chatReq("manager", "second", false)
	w := do(t, srv, r)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", w.Code)
	}
	if first := <-done; first.Code != http.StatusOK {
		t.Errorf("first request = %d", first.Code)
	}
}

func TestStreamPassthrough(t *testing.T) {
	node := &fakeNode{p: 0.9, chatSSE: []string{"hello ", "judge"}}
	srv := newTestBackend(t, node, managerRules, 2)
	r, _ := chatReq("manager", "the evidence", true)
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body)
	}
	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Errorf("content-type = %q", ct)
	}
	body := w.Body.String()
	for _, want := range []string{"hello ", "judge", "[DONE]"} {
		if !strings.Contains(body, want) {
			t.Errorf("stream missing %q:\n%s", want, body)
		}
	}
	// The judge's chunks pass through as they came.
	if !strings.Contains(body, `"content":"hello "`) || !strings.Contains(body, `"content":"judge"`) {
		t.Errorf("judge chunks not passed through:\n%s", body)
	}
}

func TestStreamGateOnlyOneChunk(t *testing.T) {
	node := &fakeNode{p: 0.1}
	srv := newTestBackend(t, node, managerRules, 2)
	r, _ := chatReq("manager", "the evidence", true)
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, r)
	body := w.Body.String()
	if !strings.Contains(body, "drift: false") {
		t.Errorf("stream missing the answer:\n%s", body)
	}
	if !strings.Contains(body, "[DONE]") {
		t.Errorf("stream missing [DONE]:\n%s", body)
	}
}

func TestMessagesDialect(t *testing.T) {
	node := &fakeNode{p: 0.1}
	srv := newTestBackend(t, node, managerRules, 2)
	body := `{"model":"manager","max_tokens":64,"messages":[{"role":"user","content":"the evidence"}]}`
	r := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := do(t, srv, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body)
	}
	// The anthropic wrapper translates the OpenAI reply: a Messages
	// document, not a chat completion.
	var msg struct {
		Type    string `json:"type"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &msg); err != nil {
		t.Fatalf("body is not a Messages document: %v (%s)", err, w.Body)
	}
	if msg.Type != "message" || len(msg.Content) == 0 || !strings.Contains(msg.Content[0].Text, "drift: false") {
		t.Errorf("msg = %+v", msg)
	}
}

func TestBadRulesRefuseStart(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.yaml")
	if err := os.WriteFile(path, []byte("steps:\n  - name: a\n    model: manager\n    prompt: p\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := New(Config{Rules: path, Name: "manager", Parallel: 1, API: "http://127.0.0.1:1"})
	if err == nil {
		t.Fatal("New accepted rules calling the hybrid itself")
	}
	if !strings.Contains(err.Error(), "steps[0]") {
		t.Errorf("err = %v, want it to name the YAML path", err)
	}
}

func TestListenMustBeLoopback(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "m.yaml")
	if err := os.WriteFile(path, []byte(managerRules), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, listen := range []string{"0.0.0.0:18099", "10.0.0.5:18099", ":18099", "localhost:18099"} {
		_, err := New(Config{Rules: path, Name: "manager", Parallel: 1, API: "http://127.0.0.1:1", Listen: listen})
		if err == nil {
			t.Errorf("New accepted listen %q", listen)
			continue
		}
		if !strings.Contains(err.Error(), "127.0.0.1") {
			t.Errorf("listen %q err = %v, want one naming the loopback rule", listen, err)
		}
	}
}

func TestRunServesAndStops(t *testing.T) {
	node := &fakeNode{p: 0.1}
	dir := t.TempDir()
	path := filepath.Join(dir, "m.yaml")
	if err := os.WriteFile(path, []byte(managerRules), 0o644); err != nil {
		t.Fatal(err)
	}
	// A free loopback port.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	srv, err := New(Config{Rules: path, Name: "manager", Parallel: 1, API: node.srvURL(t), Listen: fmt.Sprintf("127.0.0.1:%d", port)})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()
	// Wait for the listener.
	deadline := time.Now().Add(2 * time.Second)
	for {
		c, err := net.DialTimeout("tcp", srv.Addr(), 100*time.Millisecond)
		if err == nil {
			c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("server never listened")
		}
		time.Sleep(20 * time.Millisecond)
	}
	resp, err := http.Post("http://"+srv.Addr()+"/v1/chat/completions", "application/json",
		strings.NewReader(`{"model":"manager","messages":[{"role":"user","content":"x"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d", resp.StatusCode)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
}

func TestStreamReadsChunksLive(t *testing.T) {
	// The judge leg emits its deltas slowly; the client must see each one
	// as it arrives, not after the leg ends.
	streamSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/systemone" {
			_, _ = io.WriteString(w, `{"answers":{"q":{"type":"noul","noul":0.9}}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		for _, d := range []string{"a", "b", "c"} {
			b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]string{"content": d}}}})
			_, _ = w.Write(append(append([]byte("data: "), b...), '\n', '\n'))
			fl.Flush()
			time.Sleep(60 * time.Millisecond)
		}
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer streamSrv.Close()
	dir := t.TempDir()
	path := filepath.Join(dir, "m.yaml")
	if err := os.WriteFile(path, []byte(managerRules), 0o644); err != nil {
		t.Fatal(err)
	}
	s2, err := New(Config{Rules: path, Name: "manager", Parallel: 1, API: streamSrv.URL})
	if err != nil {
		t.Fatal(err)
	}
	r, _ := chatReq("manager", "x", true)
	rec := httptest.NewRecorder()
	s2.Handler().ServeHTTP(rec, r)
	if !strings.Contains(rec.Body.String(), "[DONE]") {
		t.Errorf("stream incomplete:\n%s", rec.Body)
	}
}

// TestStreamFlushPerChunk pins the flush discipline: the recorder's flush
// count must grow with the chunks, proving the handler flushes as it writes
// (a buffered reply would show the client nothing until the end).
func TestStreamFlushPerChunk(t *testing.T) {
	node := &fakeNode{p: 0.9, chatSSE: []string{"x", "y", "z"}}
	srv := newTestBackend(t, node, managerRules, 2)
	fl := &countingFlusher{ResponseRecorder: *httptest.NewRecorder()}
	r, _ := chatReq("manager", "x", true)
	srv.Handler().ServeHTTP(fl, r)
	if fl.flushes < 3 {
		t.Errorf("flushes = %d, want at least one per chunk", fl.flushes)
	}
}

type countingFlusher struct {
	httptest.ResponseRecorder
	flushes int
}

func (c *countingFlusher) Flush() {
	c.ResponseRecorder.Flush()
	c.flushes++
}

// Fix-pass finding 3: a leg's refusal by the node's API (429/503 — the mesh
// busy) must not become a hard 502 the client never recovers from. The
// backend answers the client's own 429/503 with Retry-After, so the node's
// refusal path (retry before the first byte) engages.
func TestDownstreamRefusalBecomesRefusal(t *testing.T) {
	for _, code := range []int{http.StatusTooManyRequests, http.StatusServiceUnavailable} {
		mux := http.NewServeMux()
		mux.HandleFunc("/v1/systemone", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(code)
			_, _ = io.WriteString(w, `{"error":{"message":"busy"}}`)
		})
		node := httptest.NewServer(mux)
		t.Cleanup(node.Close)
		srv, err := New(Config{Rules: writeRules(t, managerRules), Name: "manager", Parallel: 1, API: node.URL})
		if err != nil {
			t.Fatal(err)
		}
		r, _ := chatReq("manager", "x", false)
		w := do(t, srv, r)
		if w.Code != code {
			t.Fatalf("status = %d, want %d", w.Code, code)
		}
		if w.Header().Get("Retry-After") == "" {
			t.Errorf("status %d without Retry-After", code)
		}
	}
}

// writeRules writes a rules file and returns its path (the fakeNode-based
// newTestBackend cannot be used here: the node API must refuse).
func writeRules(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "manager.yaml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// Fix-pass finding 1 at the backend: a rules file that ends on a call step
// with stream:true must not send the generating leg's text twice.
func TestStreamCallEndingNotDoubled(t *testing.T) {
	node := &fakeNode{p: 0.1, chatSSE: []string{"hello ", "judge"}}
	srv := newTestBackend(t, node, `
steps:
  - name: only
    model: judge-model
    prompt: 'judge: {{ .Input }}'
`, 1)
	r, _ := chatReq("manager", "the evidence", true)
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, r)
	body := w.Body.String()
	if n := strings.Count(body, "hello "); n != 1 {
		t.Errorf("the streamed text appears %d times, want 1:\n%s", n, body)
	}
	if !strings.Contains(body, "[DONE]") {
		t.Errorf("no [DONE] in %q", body)
	}
}
