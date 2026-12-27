package route

import (
	"container/list"
	"fmt"
	"time"

	"github.com/janit/viiwork/v2/internal/supervisor"
)

// Local homes: which of this node's backends a session runs on.
//
// Until v2.20.0 a session went to the highest rendezvous hash among the
// backends that had a free slot at that moment. The hash ignores load, so two
// sessions could share a backend while another was idle, and a session whose
// backend was busy moved at once and read its whole conversation again, taking
// a slot whose own session then moved in turn (gb3, 2026-12-27: about 570k
// uncached prompt tokens per app over three backends, about 50k with one
// session pinned to each).
//
// Now a session is placed on the backend with the fewest active sessions and
// the node remembers it. A busy home is waited for, but no longer than a move
// would cost; a session that moves anyway goes home for its next turn.

// homeActive is how long after its last turn a session still counts as load on
// its backend, and still owns its place there. Agents pause between turns for
// tools and tests, so requests in flight alone would show an idle backend.
const homeActive = 10 * time.Minute

// minHomeWait: below this a move costs too little to queue for.
const minHomeWait = 250 * time.Millisecond

// errHomeBusy: the session's backend is full, another has room, and the
// request may still wait. Only Acquire and the dispatch see it.
var errHomeBusy = fmt.Errorf("%w: the session's backend is busy", ErrNoFreeSlot)

// homeBusy is how a local pick says errHomeBusy: a lease no caller mistakes
// for "no room here, try the next route". pickWithReportsLocked turns it into
// the error; it never leaves the router.
var homeBusy = &Lease{}

type localHome struct {
	ref     sessionRef
	backend string
	at      time.Time // the last turn's start or end
	running int       // the session's own requests in flight on this node
}

// localHomes is bounded by sessionMemory, least recently used first out.
type localHomes struct {
	byRef map[sessionRef]*list.Element
	order *list.List // front = most recent; values are *localHome
}

func (h *localHomes) get(ref sessionRef) *localHome {
	if e, ok := h.byRef[ref]; ok {
		return e.Value.(*localHome)
	}
	return nil
}

// touch marks the session used now, remembering it on backend when it is new.
func (h *localHomes) touch(ref sessionRef, backend string, now time.Time) *localHome {
	if h.byRef == nil {
		h.byRef, h.order = map[sessionRef]*list.Element{}, list.New()
	}
	if e, ok := h.byRef[ref]; ok {
		home := e.Value.(*localHome)
		home.at = now
		h.order.MoveToFront(e)
		return home
	}
	home := &localHome{ref: ref, backend: backend, at: now}
	h.byRef[ref] = h.order.PushFront(home)
	if h.order.Len() > sessionMemory {
		old := h.order.Back()
		h.order.Remove(old)
		delete(h.byRef, old.Value.(*localHome).ref)
	}
	return home
}

// active counts the other sessions active on each backend of ref's model.
func (h *localHomes) active(ref sessionRef, now time.Time) map[string]int {
	n := map[string]int{}
	if h.order == nil {
		return n
	}
	for e := h.order.Front(); e != nil; e = e.Next() {
		home := e.Value.(*localHome)
		if now.Sub(home.at) > homeActive {
			break // the rest are older
		}
		if home.ref.model == ref.model && home.ref != ref {
			n[home.backend]++
		}
	}
	return n
}

// pickHomeLocked picks the backend for a session's request: its home when that
// has a free slot, else the least loaded backend that does. usable are the
// healthy backends the request does not exclude. It returns nil when none has
// room, and wait when the home is worth waiting for.
func (r *Router) pickHomeLocked(req Request, usable []LocalBackend) (b LocalBackend, home *localHome, wait bool) {
	ref := sessionRef{req.Model, req.SessionKey}
	now := r.c.Now()
	home = r.homes.get(ref)
	var at LocalBackend
	if home != nil {
		for _, u := range usable {
			if u.ID() == home.backend {
				at = u
			}
		}
	}
	owns := at != nil && (home.running > 0 || now.Sub(home.at) <= homeActive)
	if owns && at.Slots() > at.InFlight() {
		return at, r.homes.touch(ref, "", now), false
	}

	active := r.homes.active(ref, now)
	least := 0
	var top uint64
	for _, u := range usable {
		if u.Slots() <= u.InFlight() {
			continue
		}
		load := max(active[u.ID()], u.InFlight())
		h := rendezvous(req.SessionKey, u.ID())
		if u == at {
			h = ^uint64(0) // a paused session's old backend may still hold its cache
		}
		if b == nil || load < least || (load == least && h > top) {
			b, least, top = u, load, h
		}
	}
	if b == nil {
		return nil, nil, false
	}
	if owns {
		// Its own request holding the home is another conversation under the
		// same key, a subagent's: there is no cache there to wait for.
		if req.homeWait && home.running == 0 {
			return nil, nil, true
		}
		return b, r.homes.touch(ref, "", now), false
	}
	home = r.homes.touch(ref, b.ID(), now)
	home.backend = b.ID()
	return b, home, false
}

// homeWaitFor is how long a request may wait for its session's backend: what
// reading the prompt again elsewhere would take by this node's own measured
// rate, and at most half the queue budget, so that a slot can still be waited
// for afterwards. 0 without a measurement: absent is not a price.
func (r *Router) homeWaitFor(req Request, budget time.Duration) time.Duration {
	if req.SessionKey == 0 || req.Forwarded || r.c.LocalScore == nil {
		return 0
	}
	_, msPer1k, ok := r.c.LocalScore(req.Model)
	if !ok {
		return 0
	}
	wait := min(time.Duration(float64(msPer1k)*req.EstK*float64(time.Millisecond)), budget/2)
	if wait < minHomeWait {
		return 0
	}
	return wait
}

func usableBackends(req Request, backends []LocalBackend) []LocalBackend {
	out := make([]LocalBackend, 0, len(backends))
	for _, b := range backends {
		if b.State() == supervisor.StateHealthy && !req.Exclude["local:"+b.ID()] {
			out = append(out, b)
		}
	}
	return out
}
