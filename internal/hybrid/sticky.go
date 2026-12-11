package hybrid

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

// maxPins bounds the sticky table: the oldest entry goes when it is full,
// the router's own session memory rule (internal/route/warm.go keeps 4096).
const maxPins = 4096

// Pins remembers which passthrough step each conversation took.
type Pins struct {
	mu  sync.Mutex
	ttl time.Duration
	m   map[string]pin
}

type pin struct {
	step string
	seen time.Time
}

// NewPins builds an empty table whose entries idle out after ttl.
func NewPins(ttl time.Duration) *Pins {
	return &Pins{ttl: ttl, m: map[string]pin{}}
}

// Get returns the conversation's step and refreshes its idle clock.
func (p *Pins) Get(key string, now time.Time) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	e, ok := p.m[key]
	if !ok {
		return "", false
	}
	if now.Sub(e.seen) > p.ttl {
		delete(p.m, key)
		return "", false
	}
	e.seen = now
	p.m[key] = e
	return e.step, true
}

// Set pins the conversation to step.
func (p *Pins) Set(key, step string, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.m[key]; !ok && len(p.m) >= maxPins {
		oldest, at := "", now
		for k, e := range p.m {
			if now.Sub(e.seen) > p.ttl {
				delete(p.m, k)
				continue
			}
			if e.seen.Before(at) {
				oldest, at = k, e.seen
			}
		}
		if len(p.m) >= maxPins && oldest != "" {
			delete(p.m, oldest)
		}
	}
	p.m[key] = pin{step: step, seen: now}
}

// Len is the number of entries, expired ones included until touched.
func (p *Pins) Len() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.m)
}

// Repin reports whether the sticky block's unless renders true for this
// input: the program runs afresh and its pick replaces the pin. A template
// that will not render counts as false, so a broken condition keeps the
// conversation where it is rather than moving it every turn.
func (st *Sticky) Repin(input string) bool {
	if st == nil || st.Unless == "" {
		return false
	}
	wt, err := parseWhen(st.Unless)
	if err != nil {
		return false
	}
	ok, err := wt.render(templateData{Input: input, First: input, Steps: map[string]map[string]any{}})
	return err == nil && ok
}

// StepByName returns the named step, nil when there is none.
func (r *Rules) StepByName(name string) *Step {
	for i := range r.Steps {
		if r.Steps[i].Name == name {
			return &r.Steps[i]
		}
	}
	return nil
}

// ConversationKey names the conversation a chat request belongs to: the
// client's own session key when it sent one (X-Session-Affinity, then
// X-Session-Id, the proxy's order), else a hash of what does not change as
// a conversation grows — its system and developer messages and its first
// user message. A client's side request (a title, a summary) carries a
// different first user message, so it is a conversation of its own and
// never moves the real one. Empty when the body has no user message.
func ConversationKey(h http.Header, body []byte) string {
	if v := h.Get("X-Session-Affinity"); v != "" {
		return v
	}
	if v := h.Get("X-Session-Id"); v != "" {
		return v
	}
	var doc struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return ""
	}
	sum := sha256.New()
	for _, m := range doc.Messages {
		switch m.Role {
		case "system", "developer":
			sum.Write([]byte(m.Role))
			sum.Write(m.Content)
			sum.Write([]byte{0})
		case "user":
			sum.Write([]byte("user"))
			sum.Write(m.Content)
			return "conv-" + hex.EncodeToString(sum.Sum(nil))[:32]
		}
	}
	return ""
}
