package route

import (
	"context"
	"errors"
	"time"
)

var (
	ErrQueueFull    = errors.New("route: queue full")
	ErrQueueTimeout = errors.New("route: no free slot before the queue timeout")
)

// dispatchTick catches slots no event announces, such as a local backend
// turning healthy, without a hook from the supervisor into the router.
const dispatchTick = 250 * time.Millisecond

type waiter struct {
	req      Request // without Exclude: a queued request may go anywhere
	enqueued time.Time
	result   chan waitResult // buffered 1
	done     bool            // dispatched, completed with an error, or left
}

type waitResult struct {
	lease *Lease
	err   error
}

// Acquire takes a slot now, or waits for one in the model's origin queue.
//
// Model-not-found and host-not-serving answer at once, and so does a forward
// with no free slot: a receiver is strict and never queues (spec section 4).
// The queue is FIFO per model and bounded by QueueMax; beyond it, ErrQueueFull.
// A waiter gives up after its budget (Request.QueueBudget, else QueueTimeout)
// with ErrQueueTimeout, or when ctx ends with ctx's error.
//
// A session whose own local backend is busy waits in the same queue although
// another backend has room, for at most homeWaitFor; then it takes any slot.
func (r *Router) Acquire(ctx context.Context, req Request) (*Lease, time.Duration, error) {
	budget := req.QueueBudget
	if budget == 0 {
		budget = r.c.QueueTimeout
	}
	homeWait := r.homeWaitFor(req, budget)
	r.mu.Lock()
	req.homeWait = homeWait > 0 && len(r.queues[req.Model]) < r.c.QueueMax
	l, err := r.pickLocked(req)
	switch {
	case err == nil:
		r.mu.Unlock()
		return l, 0, nil
	case !errors.Is(err, ErrNoFreeSlot), req.Forwarded:
		r.mu.Unlock()
		return nil, 0, err
	case req.QueueBudget < 0:
		r.mu.Unlock()
		return nil, 0, ErrQueueTimeout
	case r.c.QueueMax <= 0 || len(r.queues[req.Model]) >= r.c.QueueMax:
		r.mu.Unlock()
		return nil, 0, ErrQueueFull
	}
	w := &waiter{
		req:      Request{Model: req.Model, Host: req.Host, Prefer: req.Prefer, EstK: req.EstK, SessionKey: req.SessionKey, Images: req.Images, Decision: req.Decision, homeWait: req.homeWait},
		enqueued: time.Now(),
		result:   make(chan waitResult, 1),
	}
	r.queues[req.Model] = append(r.queues[req.Model], w)
	r.mu.Unlock()

	timer := time.NewTimer(budget)
	defer timer.Stop()
	if w.req.homeWait {
		t := time.AfterFunc(homeWait, func() { r.endHomeWait(w) })
		defer t.Stop()
	}
	select {
	case res := <-w.result:
		return res.lease, time.Since(w.enqueued), res.err
	case <-timer.C:
		if res, ok := r.leave(w); ok {
			// A lease assigned at the moment the timeout fired is used, not leaked.
			return res.lease, time.Since(w.enqueued), res.err
		}
		return nil, time.Since(w.enqueued), ErrQueueTimeout
	case <-ctx.Done():
		if res, ok := r.leave(w); ok && res.lease != nil {
			res.lease.Release()
		}
		return nil, time.Since(w.enqueued), ctx.Err()
	}
}

// endHomeWait lets a waiter take any slot from now on.
func (r *Router) endHomeWait(w *waiter) {
	r.mu.Lock()
	defer r.mu.Unlock()
	w.req.homeWait = false
	r.dispatchLocked()
}

// leave removes a waiter that stopped waiting. If dispatch completed it first,
// it returns that result.
func (r *Router) leave(w *waiter) (waitResult, bool) {
	r.mu.Lock()
	if !w.done {
		w.done = true
		r.removeWaiterLocked(w)
		r.mu.Unlock()
		return waitResult{}, false
	}
	r.mu.Unlock()
	return <-w.result, true
}

func (r *Router) removeWaiterLocked(w *waiter) {
	ws := r.queues[w.req.Model]
	for i, x := range ws {
		if x == w {
			ws = append(ws[:i], ws[i+1:]...)
			break
		}
	}
	if len(ws) == 0 {
		delete(r.queues, w.req.Model)
		return
	}
	r.queues[w.req.Model] = ws
}

// QueueTimeout is the configured wait before ErrQueueTimeout. The handler
// names it in the 429 and spends what is left of it on a final acquisition
// after a failed dispatch (Decision 17).
func (r *Router) QueueTimeout() time.Duration { return r.c.QueueTimeout }

// QueueLen is the model's current waiters: the "queued" of /v1/capacity.
func (r *Router) QueueLen(model string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.queues[model])
}

// Wake dispatches queued requests now. P6 calls it when a capacity report
// arrives and when a member joins.
func (r *Router) Wake() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dispatchLocked()
}

// released is called by every lease release.
func (r *Router) released() { r.Wake() }

// Run dispatches on a 250 ms tick while any queue is non-empty, until ctx ends.
func (r *Router) Run(ctx context.Context) {
	t := time.NewTicker(dispatchTick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r.mu.Lock()
			if len(r.queues) > 0 {
				r.dispatchLocked()
			}
			r.mu.Unlock()
		}
	}
}

// dispatchLocked scans every model's waiters in arrival order and hands a slot
// to the first waiter that has one, repeating until a full scan hands out
// nothing. Scanning past a waiter with no candidate is what keeps a request
// pinned to a full host from stalling unpinned requests behind it (Decision 7).
// A waiter whose model or pinned host is gone completes with that error, and so
// does one with an image once every host says it reads none, and one whose
// model is now listed only with another modality (ErrNotText).
//
// Within one model's scan, once an unpinned waiter finds no free slot, every
// later unpinned waiter would ask exactly the same question (queued requests
// carry no Exclude) and get the same answer, so they are skipped; FIFO order is
// unchanged because the one that was refused is still ahead of them. Pinned
// waiters are still asked: their host may have gone, which completes them with
// ErrHostNotServing. The members' reports are fetched once per call: nothing
// that changes them can run while the router mutex is held.
func (r *Router) dispatchLocked() {
	if len(r.queues) == 0 {
		return
	}
	reports := r.c.Remote.Reports()
	var scan []*waiter
	for progressed := true; progressed; {
		progressed = false
		for _, ws := range r.queues {
			// A copy: completing a waiter edits the queue being scanned.
			scan = append(scan[:0], ws...)
			// A request with an image may use fewer hosts than one without,
			// so its refusal says nothing about the requests behind it that
			// carry none; theirs covers every unpinned request.
			unpinnedFull, imagesFull := false, false
			for _, w := range scan {
				if w.req.Host == "" && (unpinnedFull || (imagesFull && w.req.Images)) {
					continue
				}
				l, err := r.pickWithReportsLocked(w.req, reports)
				switch {
				case err == nil:
					r.completeLocked(w, waitResult{lease: l})
					progressed = true
				case errors.Is(err, ErrModelNotFound), errors.Is(err, ErrHostNotServing), errors.Is(err, ErrNoImageInput), errors.Is(err, ErrNotText), errors.Is(err, ErrNotDecision):
					r.completeLocked(w, waitResult{err: err})
					progressed = true
				case errors.Is(err, errHomeBusy):
					// Another backend has room: the requests behind it may use it.
				case w.req.Host == "" && w.req.Images:
					imagesFull = true
				case w.req.Host == "":
					unpinnedFull = true
				}
			}
		}
	}
}

func (r *Router) completeLocked(w *waiter, res waitResult) {
	w.done = true
	r.removeWaiterLocked(w)
	w.result <- res
}
