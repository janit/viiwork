package backend

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// busyNode answers a passthrough forward per model: a model listed in busy
// is refused with that status for its next N asks (-1: always), anything
// else answers 200 naming the model. Every ask is recorded in order.
type busyNode struct {
	mu     sync.Mutex
	busy   map[string]int
	status int
	asks   []string
}

func (b *busyNode) url(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var doc struct {
			Model string `json:"model"`
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &doc)
		b.mu.Lock()
		b.asks = append(b.asks, doc.Model)
		n, isBusy := b.busy[doc.Model]
		if isBusy && n > 0 {
			b.busy[doc.Model] = n - 1
		}
		status := b.status
		b.mu.Unlock()
		if isBusy && n != 0 {
			w.Header().Set("Retry-After", "5")
			http.Error(w, `{"error":{"message":"full"}}`, status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"model":%q,"choices":[{"message":{"role":"assistant","content":"hi"}}]}`, doc.Model)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func (b *busyNode) asked() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.asks...)
}

func (b *busyNode) count(model string) int {
	n := 0
	for _, m := range b.asked() {
		if m == model {
			n++
		}
	}
	return n
}

// fakeClock moves only when the busy wait sleeps, so a five-minute wait
// runs in no time and its arithmetic is exact.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) after(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	c.t = c.t.Add(d)
	t := c.t
	c.mu.Unlock()
	ch := make(chan time.Time, 1)
	ch <- t
	return ch
}

const busyRules = `
sticky:
  ttl: 1h
steps:
  - name: route-hard
    model: big-model
    passthrough: true
    wait: 5m
    on_busy: route-medium
    when: '{{ contains .Input "HARD" }}'
  - name: route-medium
    model: mid-model
    passthrough: true
`

type logLines struct {
	mu    sync.Mutex
	lines []string
}

func (l *logLines) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *logLines) has(sub string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, s := range l.lines {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func newBusyBackend(t *testing.T, node *busyNode, rules string) (*Server, *logLines) {
	t.Helper()
	srv, err := New(Config{Rules: writeRules(t, rules), Name: "manager", Parallel: 2, API: node.url(t)})
	if err != nil {
		t.Fatal(err)
	}
	clock := &fakeClock{t: time.Unix(1_800_000_000, 0)}
	logs := &logLines{}
	srv.now, srv.after, srv.logf = clock.now, clock.after, logs.logf
	return srv, logs
}

func busyReq(text, session string) *http.Request {
	body := fmt.Sprintf(`{"model":"manager","messages":[{"role":"user","content":%q}]}`, text)
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	if session != "" {
		r.Header.Set("X-Session-Id", session)
	}
	return r
}

func answeredBy(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var doc struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
		t.Fatalf("reply %d is not JSON: %s", w.Code, w.Body.String())
	}
	return doc.Model
}

func TestBusyModelIsWaitedFor(t *testing.T) {
	for _, status := range []int{http.StatusTooManyRequests, http.StatusServiceUnavailable} {
		node := &busyNode{busy: map[string]int{"big-model": 3}, status: status}
		srv, logs := newBusyBackend(t, node, busyRules)
		w := do(t, srv, busyReq("HARD design question", "s1"))
		if w.Code != http.StatusOK || answeredBy(t, w) != "big-model" {
			t.Fatalf("%d: got %d from %q, want 200 from big-model", status, w.Code, answeredBy(t, w))
		}
		if got := node.asked(); len(got) != 4 || node.count("mid-model") != 0 {
			t.Errorf("%d: asks %v, want big-model four times and mid-model never", status, got)
		}
		if !logs.has("busy (") || !logs.has("waiting up to 5m0s") {
			t.Errorf("%d: no busy line in %v", status, logs.lines)
		}
	}
}

func TestStillBusyAfterWaitGoesToOnBusy(t *testing.T) {
	node := &busyNode{busy: map[string]int{"big-model": -1}, status: http.StatusTooManyRequests}
	srv, logs := newBusyBackend(t, node, busyRules)
	w := do(t, srv, busyReq("HARD design question", "s1"))
	if w.Code != http.StatusOK || answeredBy(t, w) != "mid-model" {
		t.Fatalf("got %d from %q, want 200 from mid-model", w.Code, answeredBy(t, w))
	}
	// Retry-After 5 between asks: asks at 0, 5s, ... 300s.
	if n := node.count("big-model"); n != 61 {
		t.Errorf("big-model asked %d times over the 5m wait, want 61", n)
	}
	if !logs.has("still busy after 5m0s, route-medium (mid-model) takes this turn") {
		t.Errorf("no handoff line in %v", logs.lines)
	}
}

func TestPinStaysOnBusyStep(t *testing.T) {
	node := &busyNode{busy: map[string]int{"big-model": -1}, status: http.StatusTooManyRequests}
	srv, logs := newBusyBackend(t, node, busyRules)
	if w := do(t, srv, busyReq("HARD design question", "s1")); answeredBy(t, w) != "mid-model" {
		t.Fatalf("first turn: want the handoff to mid-model")
	}
	// The model frees up: the conversation's next turn, with no keyword,
	// goes back to the hard step's model by its pin.
	node.mu.Lock()
	node.busy = map[string]int{}
	node.asks = nil
	node.mu.Unlock()
	w := do(t, srv, busyReq("and the follow-up", "s1"))
	if answeredBy(t, w) != "big-model" {
		t.Fatalf("second turn answered by %q, want big-model (the pin)", answeredBy(t, w))
	}
	if !logs.has("-> route-hard (big-model): pinned") {
		t.Errorf("no pinned line in %v", logs.lines)
	}
}

func TestStillBusyWithoutOnBusyRelaysRefusal(t *testing.T) {
	rules := strings.Replace(busyRules, "    on_busy: route-medium\n", "", 1)
	node := &busyNode{busy: map[string]int{"big-model": -1}, status: http.StatusTooManyRequests}
	srv, logs := newBusyBackend(t, node, rules)
	w := do(t, srv, busyReq("HARD design question", "s1"))
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("got %d (Retry-After %q), want the 429 relayed", w.Code, w.Header().Get("Retry-After"))
	}
	if node.count("mid-model") != 0 {
		t.Error("mid-model asked without an on_busy")
	}
	if !logs.has("refused 429") {
		t.Errorf("no refusal line in %v", logs.lines)
	}
}

func TestOnBusyWithoutWaitHandsOverAtOnce(t *testing.T) {
	rules := strings.Replace(busyRules, "    wait: 5m\n", "", 1)
	node := &busyNode{busy: map[string]int{"big-model": -1}, status: http.StatusTooManyRequests}
	srv, _ := newBusyBackend(t, node, rules)
	w := do(t, srv, busyReq("HARD design question", "s1"))
	if answeredBy(t, w) != "mid-model" || node.count("big-model") != 1 {
		t.Fatalf("answered by %q after %d asks of big-model, want mid-model after one", answeredBy(t, w), node.count("big-model"))
	}
}

func TestBusyWaitEndsWhenClientLeaves(t *testing.T) {
	node := &busyNode{busy: map[string]int{"big-model": -1}, status: http.StatusTooManyRequests}
	srv, _ := newBusyBackend(t, node, busyRules)
	r := busyReq("HARD design question", "s1")
	ctx, cancel := contextWithCancel(r)
	r = r.WithContext(ctx)
	asks := 0
	srv.after = func(time.Duration) <-chan time.Time {
		asks++
		if asks < 2 {
			ch := make(chan time.Time, 1)
			ch <- time.Time{}
			return ch
		}
		cancel()
		return make(chan time.Time) // never fires: only the client's leaving ends this pause
	}
	do(t, srv, r)
	if n := node.count("big-model"); n != 2 {
		t.Errorf("big-model asked %d times, want 2 (the client left during the second pause)", n)
	}
	if node.count("mid-model") != 0 {
		t.Error("handed to mid-model after the client left")
	}
}

func TestRoutingLineNamesGates(t *testing.T) {
	gates := newGateNodeForLog(t)
	rules := `
steps:
  - name: gate-hard
    model: judge
    systemone: true
    question: "hard?"
    criteria: {"true": "hard", "false": "not hard"}
  - name: route-hard
    model: big-model
    passthrough: true
    when: '{{ index .Steps "gate-hard" "verdict" }}'
  - name: route-medium
    model: mid-model
    passthrough: true
`
	srv, err := New(Config{Rules: writeRules(t, rules), Name: "manager", Parallel: 2, API: gates})
	if err != nil {
		t.Fatal(err)
	}
	logs := &logLines{}
	srv.logf = logs.logf
	do(t, srv, busyReq("plain question", ""))
	if !logs.has("conv ") || !logs.has("-> route-medium (mid-model): gate-hard=false") {
		t.Errorf("routing line missing or wrong: %v", logs.lines)
	}
}

func contextWithCancel(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithCancel(r.Context())
}

// newGateNodeForLog is a node whose gate always says false (p 0) and whose
// chat endpoint answers.
func newGateNodeForLog(t *testing.T) string {
	t.Helper()
	g := &gateNode{p: 0}
	return g.url(t)
}
