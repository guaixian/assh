package server

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/oulanxian/assh/internal/store"
)

// Gate lets the AI chat block on a human approval while the browser renders
// the approval card. A decision pushed by the UI releases every waiter.
type Gate struct {
	mu      sync.Mutex
	waiters map[string]chan bool
}

func NewGate() *Gate { return &Gate{waiters: map[string]chan bool{}} }

func (g *Gate) wait(ctx context.Context, id string, timeout time.Duration) (bool, error) {
	ch := make(chan bool, 1)
	g.mu.Lock()
	if existing, ok := g.waiters[id]; ok {
		g.mu.Unlock()
		close(ch)
		_ = existing
		return false, errors.New("approval already being awaited")
	}
	g.waiters[id] = ch
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		delete(g.waiters, id)
		g.mu.Unlock()
	}()
	timed := time.NewTimer(timeout)
	defer timed.Stop()
	select {
	case ok := <-ch:
		return ok, nil
	case <-ctx.Done():
		return false, ctx.Err()
	case <-timed.C:
		return false, errors.New("approval timed out")
	}
}

func (g *Gate) decide(id string, ok bool) bool {
	g.mu.Lock()
	ch, exists := g.waiters[id]
	if exists {
		delete(g.waiters, id)
	}
	g.mu.Unlock()
	if !exists {
		return false
	}
	// Send outside the lock, non-blocking: a second decide for the same id
	// finds no waiter instead of blocking forever holding the mutex.
	select {
	case ch <- ok:
	default:
	}
	return true
}

func (g *Gate) hasWaiter(id string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	_, ok := g.waiters[id]
	return ok
}

// pendingWeb maps an approval created by a browser command to the exact
// command it must run when approved. AI approvals are held by the Gate.
type pendingWeb struct {
	mu   sync.Mutex
	reqs map[string]*execIntent
}

type execIntent struct {
	Host      store.Host
	Command   string
	Timeout   time.Duration
	CreatedAt time.Time
}

// approvalTTL bounds how long a pending approval stays executable.
const approvalTTL = 15 * time.Minute

func newPendingWeb() *pendingWeb { return &pendingWeb{reqs: map[string]*execIntent{}} }

func (p *pendingWeb) put(id string, in *execIntent) {
	in.CreatedAt = time.Now()
	p.mu.Lock()
	for k, v := range p.reqs {
		if time.Since(v.CreatedAt) > approvalTTL {
			delete(p.reqs, k)
		}
	}
	p.reqs[id] = in
	p.mu.Unlock()
}

func (p *pendingWeb) peek(id string) (*execIntent, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	in, ok := p.reqs[id]
	if ok && time.Since(in.CreatedAt) > approvalTTL {
		delete(p.reqs, id)
		return nil, false
	}
	return in, ok
}

func (p *pendingWeb) take(id string) (*execIntent, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	in, ok := p.reqs[id]
	delete(p.reqs, id)
	if ok && time.Since(in.CreatedAt) > approvalTTL {
		return nil, false
	}
	return in, ok
}
