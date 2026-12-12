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

	"github.com/janit/viiwork/v2/meshapi"
)

// availNode is a node whose fleet view, alias table, gate and chat answers
// are scripted.
type availNode struct {
	mu       sync.Mutex
	slots    map[string]int    // fleet view: model -> slots on fresh hosts
	aliases  map[string]string // alias -> target
	gateDown bool              // the gate's model refuses every judgement
	readFail bool              // the fleet view cannot be read
	choice   string            // the gate's pick for a choice question
	chats    []string
}

func (n *availNode) url(t *testing.T) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc(meshapi.PathFleetCapacity, func(w http.ResponseWriter, r *http.Request) {
		n.mu.Lock()
		defer n.mu.Unlock()
		if n.readFail {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		var resp meshapi.FleetCapacityResponse
		for m, s := range n.slots {
			resp.Models = append(resp.Models, meshapi.FleetModel{Name: m, Slots: s})
		}
		_ = json.NewEncoder(w).Encode(resp)
	})
	mux.HandleFunc(meshapi.PathAliases, func(w http.ResponseWriter, r *http.Request) {
		n.mu.Lock()
		defer n.mu.Unlock()
		var resp meshapi.AliasesResponse
		for a, t := range n.aliases {
			resp.Aliases = append(resp.Aliases, meshapi.AliasInfo{Name: a, Target: t})
		}
		_ = json.NewEncoder(w).Encode(resp)
	})
	mux.HandleFunc("/v1/systemone", func(w http.ResponseWriter, r *http.Request) {
		n.mu.Lock()
		down := n.gateDown
		n.mu.Unlock()
		if down {
			http.Error(w, `{"error":{"message":"no such model"}}`, http.StatusNotFound)
			return
		}
		var q struct {
			Questions map[string]struct{ Type string } `json:"questions"`
		}
		_ = json.NewDecoder(r.Body).Decode(&q)
		if q.Questions["q"].Type == "choice" {
			n.mu.Lock()
			pick := n.choice
			n.mu.Unlock()
			fmt.Fprintf(w, `{"answers":{"q":{"type":"choice","choice":%q,"probabilities":{%q:0.7},"confidence":0.5}}}`, pick, pick)
			return
		}
		_, _ = io.WriteString(w, `{"answers":{"q":{"type":"noul","noul":0}}}`)
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var doc struct{ Model string }
		_ = json.NewDecoder(r.Body).Decode(&doc)
		n.mu.Lock()
		n.chats = append(n.chats, doc.Model)
		n.mu.Unlock()
		fmt.Fprintf(w, `{"model":%q,"choices":[{"message":{"role":"assistant","content":"hi"}}]}`, doc.Model)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

func (n *availNode) set(f func()) {
	n.mu.Lock()
	defer n.mu.Unlock()
	f()
}

const availRules = `
availability:
  fail_after: 15m
steps:
  - name: gate-hard
    model: judge
    systemone: true
    question: "hard?"
    criteria: {"true": "hard", "false": "not hard"}
    on_error: route-hard
    when: '{{ not (contains .Input "HARD") }}'
  - name: route-hard
    model: coder-hard
    passthrough: true
    when: '{{ or (contains .Input "HARD") (and (has .Steps "gate-hard") (index .Steps "gate-hard" "verdict")) }}'
  - name: route-medium
    model: coder-medium
    passthrough: true
`

func newAvailBackend(t *testing.T, node *availNode, rules string) (*Server, *fakeClock, *logLines) {
	t.Helper()
	srv, err := New(Config{Rules: writeRules(t, rules), Name: "manager", Parallel: 2, API: node.url(t)})
	if err != nil {
		t.Fatal(err)
	}
	clock := &fakeClock{t: time.Unix(1_800_000_000, 0)}
	logs := &logLines{}
	srv.now, srv.logf = clock.now, logs.logf
	return srv, clock, logs
}

func (c *fakeClock) advance(d time.Duration) { c.after(d) }

func poll(t *testing.T, srv *Server) {
	t.Helper()
	if err := srv.avail.poll(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func healthyNode() *availNode {
	return &availNode{
		slots:   map[string]int{"judge": 1, "big": 2, "mid": 4},
		aliases: map[string]string{"coder-hard": "big", "coder-medium": "mid"},
	}
}

func TestUnavailableTargetRefusedAfterFailAfter(t *testing.T) {
	node := healthyNode()
	srv, clock, logs := newAvailBackend(t, node, availRules)
	poll(t, srv)

	// big goes away: the alias would fall back, and for 15 minutes it may.
	node.set(func() { delete(node.slots, "big") })
	poll(t, srv)
	clock.advance(14 * time.Minute)
	poll(t, srv)
	if w := do(t, srv, busyReq("HARD question", "")); w.Code != http.StatusOK {
		t.Fatalf("within fail_after: got %d, want the forward to go ahead", w.Code)
	}

	clock.advance(2 * time.Minute)
	poll(t, srv)
	node.set(func() { node.chats = nil })
	w := do(t, srv, busyReq("HARD question", ""))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("after fail_after: got %d, want 500", w.Code)
	}
	body := w.Body.String()
	for _, want := range []string{"model_unavailable", "route-hard", "coder-hard (alias of big)", "over 15m0s", "refusing rather than falling back"} {
		if !strings.Contains(body, want) {
			t.Errorf("500 body %s lacks %q", body, want)
		}
	}
	if len(node.chats) != 0 {
		t.Errorf("forwarded %v despite the refusal", node.chats)
	}
	if !logs.has("has no host serving it") {
		t.Errorf("no availability line in %v", logs.lines)
	}

	// A medium question is untouched by the hard tier's outage.
	if w := do(t, srv, busyReq("medium question", "")); w.Code != http.StatusOK {
		t.Errorf("a request not needing big: got %d, want 200", w.Code)
	}

	// big returns: served again at once.
	node.set(func() { node.slots["big"] = 2 })
	poll(t, srv)
	if w := do(t, srv, busyReq("HARD question", "")); w.Code != http.StatusOK {
		t.Errorf("after recovery: got %d, want 200", w.Code)
	}
	if !logs.has("is served again") {
		t.Errorf("no recovery line in %v", logs.lines)
	}
}

func TestUnreadableFleetViewIsNotUnavailable(t *testing.T) {
	node := healthyNode()
	srv, clock, _ := newAvailBackend(t, node, availRules)
	poll(t, srv)
	node.set(func() { node.readFail = true })
	for i := 0; i < 5; i++ {
		clock.advance(10 * time.Minute)
		if err := srv.avail.poll(context.Background()); err == nil {
			t.Fatal("poll of an unreadable fleet view: want an error")
		}
	}
	if w := do(t, srv, busyReq("HARD question", "")); w.Code != http.StatusOK {
		t.Errorf("node view unreadable for 50m: got %d, want 200 (cannot say is not unavailable)", w.Code)
	}
}

func TestDeadGateRefusedAfterFailAfter(t *testing.T) {
	node := healthyNode()
	srv, clock, _ := newAvailBackend(t, node, availRules)
	node.set(func() { node.gateDown = true })
	poll(t, srv)

	// The gate errors while judge is still served: its on_error jump is the
	// rules' own choice, not a silent fallback.
	if w := do(t, srv, busyReq("question", "")); w.Code != http.StatusOK {
		t.Fatalf("gate erroring, judge served: got %d, want 200", w.Code)
	}

	node.set(func() { delete(node.slots, "judge") })
	poll(t, srv)
	clock.advance(16 * time.Minute)
	poll(t, srv)
	w := do(t, srv, busyReq("question", ""))
	if w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), "step gate-hard needs judge") {
		t.Fatalf("dead gate: got %d %s, want 500 naming gate-hard and judge", w.Code, w.Body.String())
	}
	// A keyword skips the gate, so it does not need judge.
	if w := do(t, srv, busyReq("HARD question", "")); w.Code != http.StatusOK {
		t.Errorf("keyword request with the gate dead: got %d, want 200", w.Code)
	}
}

func TestNoFailAfterNeverRefuses(t *testing.T) {
	node := healthyNode()
	srv, _, _ := newAvailBackend(t, node, strings.Replace(availRules, "availability:\n  fail_after: 15m\n", "", 1))
	if srv.avail != nil {
		t.Fatal("watcher built without fail_after")
	}
	node.set(func() { delete(node.slots, "big") })
	if w := do(t, srv, busyReq("HARD question", "")); w.Code != http.StatusOK {
		t.Errorf("got %d, want 200", w.Code)
	}
}

func TestRoutingLineSaysWhenAGateFailed(t *testing.T) {
	node := healthyNode()
	node.gateDown = true
	srv, _, logs := newAvailBackend(t, node, availRules)
	if w := do(t, srv, busyReq("question", "")); w.Code != http.StatusOK {
		t.Fatalf("got %d, want 200", w.Code)
	}
	if !logs.has("gate-hard=error") || logs.has("no gate asked") {
		t.Errorf("a failed gate must be logged as gate-hard=error: %v", logs.lines)
	}
}

func TestRoutingLineNamesTheChoice(t *testing.T) {
	node := healthyNode()
	node.choice = "hard"
	rules := `
steps:
  - name: gate-effort
    model: judge
    systemone: true
    question: "effort?"
    choices: {easy: "e", medium: "m", hard: "h"}
  - name: route-hard
    model: coder-hard
    passthrough: true
    when: '{{ eq (index .Steps "gate-effort" "choice") "hard" }}'
  - name: route-medium
    model: coder-medium
    passthrough: true
`
	srv, _, logs := newAvailBackend(t, node, rules)
	if w := do(t, srv, busyReq("question", "")); w.Code != http.StatusOK {
		t.Fatalf("got %d, want 200", w.Code)
	}
	if !logs.has("-> route-hard (coder-hard): gate-effort=hard(0.70)") {
		t.Errorf("the routing line must name the choice and its probability: %v", logs.lines)
	}
}
