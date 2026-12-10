package hybrid

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestConversationKey(t *testing.T) {
	turn1 := `{"messages":[{"role":"system","content":"s"},{"role":"user","content":"build it"}]}`
	turn3 := `{"messages":[{"role":"system","content":"s"},{"role":"user","content":"build it"},{"role":"assistant","content":"ok"},{"role":"user","content":"now test it"}]}`
	title := `{"messages":[{"role":"user","content":"<session>build it</session> Write the title."}]}`
	k1, k3, kt := ConversationKey(http.Header{}, []byte(turn1)), ConversationKey(http.Header{}, []byte(turn3)), ConversationKey(http.Header{}, []byte(title))
	if k1 == "" || k1 != k3 {
		t.Fatalf("a growing conversation changed key: %q %q", k1, k3)
	}
	if kt == k1 {
		t.Fatal("a title request shares the conversation's key")
	}
	if !strings.HasPrefix(k1, "conv-") {
		t.Fatalf("key %q", k1)
	}
	other := ConversationKey(http.Header{}, []byte(`{"messages":[{"role":"system","content":"t"},{"role":"user","content":"build it"}]}`))
	if other == k1 {
		t.Fatal("a different system prompt shares the key")
	}
	h := http.Header{}
	h.Set("X-Session-Id", "sid")
	if ConversationKey(h, []byte(turn1)) != "sid" {
		t.Fatal("the client's session id is not the key")
	}
	h.Set("X-Session-Affinity", "aff")
	if ConversationKey(h, []byte(turn1)) != "aff" {
		t.Fatal("affinity does not win over session id")
	}
	if ConversationKey(http.Header{}, []byte(`{"messages":[]}`)) != "" {
		t.Fatal("no user message, yet a key")
	}
}

func TestPins(t *testing.T) {
	now := time.Unix(1000, 0)
	p := NewPins(time.Minute)
	p.Set("a", "hard", now)
	if s, ok := p.Get("a", now.Add(50*time.Second)); !ok || s != "hard" {
		t.Fatalf("got %q %v", s, ok)
	}
	// The Get refreshed the idle clock.
	if _, ok := p.Get("a", now.Add(100*time.Second)); !ok {
		t.Fatal("a touched pin expired")
	}
	if _, ok := p.Get("a", now.Add(200*time.Second)); ok {
		t.Fatal("an idle pin survived its ttl")
	}
	for i := 0; i < maxPins+10; i++ {
		p.Set(string(rune(i+1)), "x", now.Add(time.Duration(i)*time.Millisecond))
	}
	if p.Len() > maxPins {
		t.Fatalf("table grew to %d", p.Len())
	}
}

func TestStickyValidation(t *testing.T) {
	_, err := Parse([]byte("sticky: {ttl: 1h}\nsteps:\n  - name: a\n    answer: x\n"), "self")
	if err == nil || !strings.Contains(err.Error(), "no passthrough step") {
		t.Fatalf("err %v", err)
	}
	_, err = Parse([]byte("sticky: {ttl: 0s}\nsteps:\n  - name: p\n    model: m\n    passthrough: true\n"), "self")
	if err == nil || !strings.Contains(err.Error(), "sticky.ttl") {
		t.Fatalf("err %v", err)
	}
	r, err := Parse([]byte("sticky: {}\nsteps:\n  - name: p\n    model: m\n    passthrough: true\n"), "self")
	if err != nil || r.Sticky.TTL != DefaultStickyTTL {
		t.Fatalf("default ttl: %v %v", err, r)
	}
}

func TestRoutingCoderRepin(t *testing.T) {
	r := routingRules(t)
	if r.Sticky == nil {
		t.Fatal("routing-coder has no sticky block")
	}
	for in, want := range map[string]bool{
		"EFFORT_IS_HARD do it":      true,
		"do it EFFORT_IS_EASY":      true,
		"keep going":                false,
		"<s>x EFFORT_IS_HARD</s> t": false,
	} {
		if got := r.Sticky.Repin(in); got != want {
			t.Errorf("Repin(%q) = %v, want %v", in, got, want)
		}
	}
}
