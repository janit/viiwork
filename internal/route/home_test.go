package route

import (
	"context"
	"testing"
	"time"
)

// homeRouter serves "m" from backends m/0..m/n-1. msPer1k is this node's
// measured prefill cost, which prices a move; 0 = not measured.
func homeRouter(c *clock, queueTimeout time.Duration, msPer1k, slots, n int) (*Router, []*fakeBackend) {
	local := newFakeLocal()
	var bs []*fakeBackend
	for i := 0; i < n; i++ {
		bs = append(bs, newFakeBackend("m/"+string(rune('0'+i)), slots))
	}
	local.add("m", bs...)
	cfg := Config{Self: "self", Local: local, Remote: &fakeReports{}, StaleAfter: time.Hour, QueueMax: 8, QueueTimeout: queueTimeout,
		LocalScore: func(string) (int, int, bool) { return 0, msPer1k, msPer1k > 0 }}
	if c != nil {
		cfg.Now = c.Now
	}
	return New(cfg), bs
}

func pickBackend(t *testing.T, r *Router, key uint64) *Lease {
	t.Helper()
	l, err := r.Pick(Request{Model: "m", SessionKey: key, EstK: 50})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// gb3, 2026-12-27: two sessions shared one backend for 50 minutes while
// another was idle. Agents pause between turns, so no request is in flight
// when the next session arrives: only the remembered homes tell.
func TestNewSessionsSpreadEvenlyBetweenTurns(t *testing.T) {
	for _, slots := range []int{1, 2} {
		for seed := uint64(1); seed <= 40; seed++ {
			r, _ := homeRouter(&clock{now: t0}, time.Second, 0, slots, 3)
			seen := map[string]int{}
			for k := uint64(0); k < 6; k++ {
				l := pickBackend(t, r, seed*0x9e3779b97f4a7c15+k*0xbf58476d1ce4e5b9)
				seen[l.Target().BackendID]++
				l.Release()
			}
			if seen["m/0"] != 2 || seen["m/1"] != 2 || seen["m/2"] != 2 {
				t.Fatalf("slots %d seed %d: six sessions over three backends landed %v", slots, seed, seen)
			}
		}
	}
}

// As many sessions as slots: whatever order their turns come in, none is
// ever moved off its backend.
func TestSessionsNeverMoveWhileSlotsSuffice(t *testing.T) {
	for seed := uint64(1); seed <= 40; seed++ {
		r, _ := homeRouter(&clock{now: t0}, time.Second, 0, 1, 3)
		homes := map[uint64]string{}
		for round := 0; round < 12; round++ {
			var held []*Lease
			for i := 0; i < 3; i++ {
				key := seed*0x9e3779b97f4a7c15 + uint64((round*(round+1)/2+i)%3)*0xbf58476d1ce4e5b9
				l := pickBackend(t, r, key)
				held = append(held, l)
				if h, ok := homes[key]; ok && h != l.Target().BackendID {
					t.Fatalf("seed %d round %d: a session moved from %s to %s", seed, round, h, l.Target().BackendID)
				}
				homes[key] = l.Target().BackendID
			}
			for _, l := range held {
				l.Release()
			}
		}
	}
}

// A session that paused past the window keeps its backend unless another one
// is less loaded by then.
func TestIdleSessionIsPlacedAgain(t *testing.T) {
	c := &clock{now: t0}
	r, _ := homeRouter(c, time.Second, 0, 1, 2)
	l := pickBackend(t, r, 1)
	home := l.Target().BackendID
	l.Release()
	c.set(c.Now().Add(2 * homeActive))
	l = pickBackend(t, r, 1)
	if got := l.Target().BackendID; got != home {
		t.Fatalf("back after a pause it went to %s; %s is no busier", got, home)
	}
	l.Release()

	c.set(c.Now().Add(2 * homeActive))
	var other uint64 // a session that settles on the paused one's backend
	for k := uint64(2); other == 0; k++ {
		r2, _ := homeRouter(c, time.Second, 0, 1, 2)
		l := pickBackend(t, r2, k)
		if l.Target().BackendID == home {
			other = k
		}
	}
	pickBackend(t, r, other).Release()
	l = pickBackend(t, r, 1)
	if got := l.Target().BackendID; got == home {
		t.Fatalf("back after a pause it shares %s with an active session; the other backend is empty", got)
	}
}

func TestSessionLeavesAnUnhealthyHome(t *testing.T) {
	r, bs := homeRouter(&clock{now: t0}, time.Second, 0, 1, 2)
	l := pickBackend(t, r, 1)
	home := l.Target().BackendID
	l.Release()
	for _, b := range bs {
		if b.id == home {
			b.set(0)
		}
	}
	l = pickBackend(t, r, 1)
	next := l.Target().BackendID
	if next == home {
		t.Fatal("picked an unhealthy backend")
	}
	l.Release()
	for _, b := range bs {
		b.set(newFakeBackend("", 1).state)
	}
	l = pickBackend(t, r, 1)
	if got := l.Target().BackendID; got != next {
		t.Fatalf("went back to %s, whose cache died with it; its cache is on %s", got, next)
	}
}

// busyHome gives session 1 a home and fills it with another request.
func busyHome(t *testing.T, r *Router, bs []*fakeBackend) (home string, free func()) {
	t.Helper()
	l := pickBackend(t, r, 1)
	home = l.Target().BackendID
	l.Release()
	for _, b := range bs {
		if b.id == home {
			b.Acquire()
			return home, func() { b.Release(); r.Wake() }
		}
	}
	t.Fatal("no home")
	return "", nil
}

func acquireSession(r *Router, req Request) <-chan acquired {
	req.Model = "m"
	return acquireAsync(&fixture{router: r}, context.Background(), req)
}

func TestSessionWaitsForItsBusyHome(t *testing.T) {
	r, bs := homeRouter(nil, 10*time.Second, 100, 1, 2) // a move costs 50 x 100 ms = 5 s
	home, free := busyHome(t, r, bs)
	ch := acquireSession(r, Request{SessionKey: 1, EstK: 50})
	waitQueue(t, &fixture{router: r}, "m", 1)

	// The free backend is still there for everyone else, queued behind or not.
	l, err := r.Pick(Request{Model: "m"})
	if err != nil || l.Target().BackendID == home {
		t.Fatalf("a request without a session got %+v %v", l, err)
	}
	l.Release()

	free()
	a := recv(t, ch, time.Second)
	if a.err != nil || a.lease.Target().BackendID != home {
		t.Fatalf("got %+v %v, want the freed home %s", a.lease, a.err, home)
	}
}

// The wait is bounded by the price of a move and by half the queue budget;
// afterwards the session runs elsewhere and returns home for its next turn.
func TestSessionStopsWaitingForItsHome(t *testing.T) {
	for _, tc := range []struct {
		name     string
		budget   time.Duration
		ms       int
		min, max time.Duration
	}{
		{"price of a move", 10 * time.Second, 6, 280 * time.Millisecond, 2 * time.Second}, // 50 x 6 ms
		{"half the budget", 600 * time.Millisecond, 1000, 280 * time.Millisecond, 590 * time.Millisecond},
		{"price unknown", 10 * time.Second, 0, 0, 200 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r, bs := homeRouter(nil, tc.budget, tc.ms, 1, 2)
			home, free := busyHome(t, r, bs)
			start := time.Now()
			a := recv(t, acquireSession(r, Request{SessionKey: 1, EstK: 50}), 5*time.Second)
			took := time.Since(start)
			if a.err != nil || a.lease.Target().BackendID == home {
				t.Fatalf("got %+v %v; its home is still busy", a.lease, a.err)
			}
			if took < tc.min || took > tc.max {
				t.Fatalf("moved after %v, want %v to %v", took, tc.min, tc.max)
			}
			a.lease.Release()
			free()
			if l := pickBackend(t, r, 1); l.Target().BackendID != home {
				t.Fatalf("next turn on %s, want its home %s", l.Target().BackendID, home)
			}
		})
	}
}

// Who must not wait: a forward (the receiver is strict), a caller that may
// not queue, a session whose own request holds the home (a second
// conversation under one key), and anyone when the queue is full.
func TestNoWaitForABusyHome(t *testing.T) {
	quick := func(t *testing.T, r *Router, home string, req Request) {
		t.Helper()
		a := recv(t, acquireSession(r, req), 500*time.Millisecond)
		if a.err != nil || a.lease.Target().BackendID == home {
			t.Fatalf("got %+v %v, want the other backend at once", a.lease, a.err)
		}
	}
	t.Run("forward", func(t *testing.T) {
		r, bs := homeRouter(nil, 10*time.Second, 100, 1, 2)
		home, _ := busyHome(t, r, bs)
		quick(t, r, home, Request{SessionKey: 1, EstK: 50, Forwarded: true})
	})
	t.Run("no queueing", func(t *testing.T) {
		r, bs := homeRouter(nil, 10*time.Second, 100, 1, 2)
		home, _ := busyHome(t, r, bs)
		quick(t, r, home, Request{SessionKey: 1, EstK: 50, QueueBudget: -1})
	})
	t.Run("own request", func(t *testing.T) {
		r, _ := homeRouter(nil, 10*time.Second, 100, 1, 2)
		l := pickBackend(t, r, 1)
		quick(t, r, l.Target().BackendID, Request{SessionKey: 1, EstK: 50})
	})
	t.Run("queue full", func(t *testing.T) {
		r, bs := homeRouter(nil, 10*time.Second, 100, 1, 2)
		r.c.QueueMax = 0
		home, _ := busyHome(t, r, bs)
		quick(t, r, home, Request{SessionKey: 1, EstK: 50})
	})
}

// A session waiting for its home says nothing about the requests behind it.
func TestHomeWaiterDoesNotBlockTheQueue(t *testing.T) {
	r, bs := homeRouter(nil, 10*time.Second, 100, 1, 2)
	home, _ := busyHome(t, r, bs)
	acquireSession(r, Request{SessionKey: 1, EstK: 50})
	waitQueue(t, &fixture{router: r}, "m", 1)
	var other *fakeBackend
	for _, b := range bs {
		if b.id != home {
			other = b
		}
	}
	other.Acquire()
	ch := acquireSession(r, Request{})
	waitQueue(t, &fixture{router: r}, "m", 2)
	other.Release()
	r.Wake()
	if a := recv(t, ch, time.Second); a.err != nil || a.lease.Target().BackendID != other.id {
		t.Fatalf("got %+v %v, want %s", a.lease, a.err, other.id)
	}
}
