package backend

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/janit/viiwork/v2/internal/api"
)

const passRules = `
steps:
  - name: route-hard
    model: big-model
    passthrough: true
    strip_words: [EFFORT_IS_HARD]
    when: '{{ contains .Input "EFFORT_IS_HARD" }}'
  - name: route-medium
    model: mid-model
    passthrough: true
`

// passNode records what a passthrough forward delivered and answers with a
// scripted status and body.
type passNode struct {
	mu      sync.Mutex
	body    map[string]any
	session string
	status  int
	reply   string
	sse     bool
}

func (p *passNode) url(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		p.mu.Lock()
		_ = json.Unmarshal(raw, &p.body)
		p.session = r.Header.Get("X-Session-Id")
		status, reply, sse := p.status, p.reply, p.sse
		p.mu.Unlock()
		if sse {
			w.Header().Set("Content-Type", "text/event-stream")
		} else {
			w.Header().Set("Content-Type", "application/json")
		}
		if status == http.StatusServiceUnavailable {
			w.Header().Set("Retry-After", "7")
		}
		if status == 0 {
			status = http.StatusOK
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func newPassBackend(t *testing.T, node *passNode) *Server {
	t.Helper()
	path := filepath.Join(t.TempDir(), "manager.yaml")
	if err := os.WriteFile(path, []byte(passRules), 0o644); err != nil {
		t.Fatal(err)
	}
	srv, err := New(Config{Rules: path, Name: "manager", Parallel: 2, API: node.url(t)})
	if err != nil {
		t.Fatal(err)
	}
	return srv
}

const clientBody = `{"model":"manager","stream":%s,"temperature":0.2,
 "tools":[{"type":"function","function":{"name":"read_file"}}],
 "messages":[{"role":"system","content":"be terse"},
  {"role":"user","content":[{"type":"text","text":"refactor"},{"type":"text","text":"EFFORT_IS_HARD"}]},
  {"role":"assistant","content":"ok"},
  {"role":"tool","tool_call_id":"1","content":"file body"}]}`

func TestPassthroughForwardsWholeRequest(t *testing.T) {
	node := &passNode{reply: `{"model":"big-model","choices":[{"message":{"role":"assistant","content":"done"}}]}`}
	srv := newPassBackend(t, node)
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(strings.Replace(clientBody, "%s", "false", 1)))
	r.Header.Set("X-Session-Id", "s-1")
	w := do(t, srv, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"content":"done"`) {
		t.Fatalf("reply %d %s", w.Code, w.Body.String())
	}
	// The tier came from a keyword inside an array-of-parts user message.
	if node.body["model"] != "big-model" {
		t.Fatalf("forwarded model %v, want big-model", node.body["model"])
	}
	if msgs, _ := node.body["messages"].([]any); len(msgs) != 4 {
		t.Fatalf("forwarded %d messages, want all 4", len(msgs))
	}
	if _, ok := node.body["tools"]; !ok || node.body["temperature"] != 0.2 {
		t.Fatalf("tools or temperature lost: %v", node.body)
	}
	// The keyword is gone from the user's text parts, and only from there.
	msgs, _ := node.body["messages"].([]any)
	parts := msgs[1].(map[string]any)["content"].([]any)
	if got := parts[1].(map[string]any)["text"]; got != "" {
		t.Fatalf("keyword part forwarded as %q", got)
	}
	if got := parts[0].(map[string]any)["text"]; got != "refactor" {
		t.Fatalf("text part changed to %q", got)
	}
	if got := msgs[0].(map[string]any)["content"]; got != "be terse" {
		t.Fatalf("system message changed to %q", got)
	}
	if node.session != "s-1" {
		t.Fatalf("session header %q not forwarded", node.session)
	}
}

func TestPassthroughStreamRelayed(t *testing.T) {
	sse := "data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\ndata: [DONE]\n\n"
	node := &passNode{reply: sse, sse: true}
	srv := newPassBackend(t, node)
	req, _ := chatReq("manager", "plain question", true)
	w := do(t, srv, req)
	if node.body["model"] != "mid-model" {
		t.Fatalf("forwarded model %v, want mid-model", node.body["model"])
	}
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "text/event-stream" || w.Body.String() != sse {
		t.Fatalf("relay %d %q %q", w.Code, w.Header().Get("Content-Type"), w.Body.String())
	}
}

func TestPassthroughRefusalRelayed(t *testing.T) {
	node := &passNode{status: http.StatusServiceUnavailable, reply: `{"error":{"message":"no host"}}`}
	srv := newPassBackend(t, node)
	for _, stream := range []bool{false, true} {
		req, _ := chatReq("manager", "x", stream)
		w := do(t, srv, req)
		if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") != "7" {
			t.Fatalf("stream=%v: %d retry-after %q", stream, w.Code, w.Header().Get("Retry-After"))
		}
	}
}

func TestLastUserContentParts(t *testing.T) {
	_, got := api.UserTexts([]byte(`{"messages":[{"role":"user","content":"old"},
		{"role":"user","content":[{"type":"image_url","image_url":{"url":"x"}},{"type":"text","text":"a"},{"type":"text","text":"b"}]},
		{"role":"tool","content":"t"}]}`))
	if got != "a\nb" {
		t.Fatalf("got %q", got)
	}
}

func TestFirstUserContent(t *testing.T) {
	got, _ := api.UserTexts([]byte(`{"messages":[{"role":"system","content":"s"},
		{"role":"user","content":[{"type":"text","text":"the task"}]},
		{"role":"assistant","content":"x"},{"role":"user","content":"later"}]}`))
	if got != "the task" {
		t.Fatalf("got %q", got)
	}
	if got, _ := api.UserTexts([]byte(`{"messages":[{"role":"system","content":"s"}]}`)); got != "" {
		t.Fatalf("no user message: got %q", got)
	}
}

func TestStripWordsStringContent(t *testing.T) {
	node := &passNode{reply: `{"choices":[{"message":{"content":"ok"}}]}`}
	srv := newPassBackend(t, node)
	req, _ := chatReq("manager", "what is love EFFORT_IS_HARD", false)
	do(t, srv, req)
	msgs, _ := node.body["messages"].([]any)
	if got := msgs[0].(map[string]any)["content"]; got != "what is love" {
		t.Fatalf("forwarded %q", got)
	}
}

const stickyRules = `
sticky:
  ttl: 1h
  unless: '{{ eq (lastWord .Input) "REROUTE" }}'
steps:
  - name: gate
    model: clef
    systemone: true
    question: "hard?"
    criteria: {"true": "hard", "false": "not"}
  - name: route-hard
    model: big-model
    passthrough: true
    when: '{{ index .Steps "gate" "verdict" }}'
  - name: route-medium
    model: mid-model
    passthrough: true
`

// gateNode answers the decision leg with p and records every chat forward.
type gateNode struct {
	mu       sync.Mutex
	p        float64
	gates    int
	models   []string
	affinity []string
}

func (g *gateNode) url(t *testing.T) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/systemone", func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		g.gates++
		p := g.p
		g.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"answers":{"q":{"type":"noul","noul":`+strconv.FormatFloat(p, 'f', -1, 64)+`}}}`)
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var doc struct{ Model string }
		_ = json.NewDecoder(r.Body).Decode(&doc)
		g.mu.Lock()
		g.models = append(g.models, doc.Model)
		g.affinity = append(g.affinity, r.Header.Get("X-Session-Affinity"))
		g.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestStickyConversation(t *testing.T) {
	g := &gateNode{p: 0.9}
	path := filepath.Join(t.TempDir(), "r.yaml")
	if err := os.WriteFile(path, []byte(stickyRules), 0o644); err != nil {
		t.Fatal(err)
	}
	srv, err := New(Config{Rules: path, Name: "manager", Parallel: 2, API: g.url(t)})
	if err != nil {
		t.Fatal(err)
	}
	send := func(msgs string) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
			strings.NewReader(`{"model":"manager","messages":[{"role":"system","content":"sys"},{"role":"user","content":"design it"}`+msgs+`]}`))
		if w := do(t, srv, r); w.Code != http.StatusOK {
			t.Fatalf("status %d %s", w.Code, w.Body.String())
		}
	}
	send("")                                                                            // graded hard
	g.p = 0.1                                                                           // the gate would now say medium
	send(`,{"role":"assistant","content":"a"},{"role":"user","content":"more"}`)        // pinned: no gate
	send(`,{"role":"assistant","content":"a"},{"role":"user","content":"now REROUTE"}`) // re-graded: medium
	send(`,{"role":"assistant","content":"b"},{"role":"user","content":"again"}`)       // pinned to medium
	want := []string{"big-model", "big-model", "mid-model", "mid-model"}
	if strings.Join(g.models, ",") != strings.Join(want, ",") {
		t.Fatalf("routed %v, want %v", g.models, want)
	}
	if g.gates != 2 {
		t.Fatalf("gate asked %d times, want 2 (first turn and the reroute)", g.gates)
	}
	for i, a := range g.affinity {
		if a == "" || a != g.affinity[0] {
			t.Fatalf("forward %d carried affinity %q, want the conversation's key %q", i, a, g.affinity[0])
		}
	}
}
