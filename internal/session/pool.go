package session

import (
	"context"
	"errors"
	"rolex/internal/backend/claude"
	"sync"
	"time"
)

type Stream interface {
	Send(context.Context, string, func(string)) (claude.Result, error)
	Close()
}
type Open func() (Stream, error)
type slot struct {
	localOnly bool
	client    Stream
	account   string
	retire    bool
	busy      bool
	timer     *time.Timer
	last      time.Time
}
type Pool struct {
	mu      sync.Mutex
	items   map[string]*slot
	max     int
	idle    time.Duration
	closed  bool
	changed chan struct{}
}

func New() *Pool {
	return &Pool{items: make(map[string]*slot), max: 2, idle: 10 * time.Minute, changed: make(chan struct{})}
}
func (p *Pool) signal() { close(p.changed); p.changed = make(chan struct{}) }
func (p *Pool) drop(key string) {
	s := p.items[key]
	delete(p.items, key)
	if s.timer != nil {
		s.timer.Stop()
	}
	s.client.Close()
	p.signal()
}
func (p *Pool) acquire(ctx context.Context, key, account string, start Open) (*slot, error) {
	for {
		p.mu.Lock()
		if ctx.Err() != nil || p.closed {
			p.mu.Unlock()
			return nil, context.Canceled
		}
		s := p.items[key]
		if s != nil && !s.busy && s.localOnly != claude.LocalOnly(ctx) {
			p.drop(key)
			s = nil
		}
		if account != "" && s == nil {
			// A refresh and native session state are shared by all turns on this
			// login. Retire its previous idle session, or wait for it to finish.
			blocked := false
			for other, item := range p.items {
				if item.account != account {
					continue
				}
				if item.busy {
					blocked = true
				} else {
					p.drop(other)
				}
				break
			}
			if blocked {
				wake := p.changed
				p.mu.Unlock()
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-wake:
				}
				continue
			}
		}
		if s == nil && len(p.items) == p.max {
			var oldest *slot
			var k string
			for id, item := range p.items {
				if !item.busy && (oldest == nil || item.last.Before(oldest.last)) {
					oldest = item
					k = id
				}
			}
			if oldest != nil {
				p.drop(k)
			}
		}
		if s == nil && len(p.items) < p.max {
			c, e := start()
			if e != nil {
				p.mu.Unlock()
				return nil, e
			}
			s = &slot{client: c, account: account, localOnly: claude.LocalOnly(ctx)}
			p.items[key] = s
		}
		if s != nil && !s.busy {
			s.busy = true
			if s.timer != nil {
				s.timer.Stop()
			}
			p.mu.Unlock()
			return s, nil
		}
		wake := p.changed
		p.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-wake:
		}
	}
}
func (p *Pool) Turn(ctx context.Context, key, account string, start Open, text string, delta func(string), check func() error) (claude.Result, error) {
	if key == "" {
		return claude.Result{}, errors.New("missing binding")
	}
	s, e := p.acquire(ctx, key, account, start)
	if e != nil {
		return claude.Result{}, e
	}
	var r claude.Result
	if e = check(); e == nil {
		r, e = s.client.Send(ctx, text, delta)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	s.busy = false
	if e != nil || p.closed || ctx.Err() != nil {
		p.drop(key)
		if e == nil {
			e = context.Canceled
		}
		return claude.Result{}, e
	}
	if s.retire {
		p.drop(key)
		return r, nil
	}
	s.last = time.Now()
	stamp := s.last
	s.timer = time.AfterFunc(p.idle, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.items[key] == s && !s.busy && s.last == stamp {
			p.drop(key)
		}
	})
	p.signal()
	return r, nil
}

// Discard closes an idle process when its binding is invalidated.
func (p *Pool) Discard(key string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if s := p.items[key]; s != nil && !s.busy {
		p.drop(key)
	}
}

// Retire active processes after their current turn, so a model change also applies to busy conversations.
func (p *Pool) DiscardIdle() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for k, s := range p.items {
		s.retire = true
		if !s.busy {
			p.drop(k)
		}
	}
	p.signal()
}

// Cancel the workers' parent context before closing the pool.
func (p *Pool) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	for k, s := range p.items {
		if !s.busy {
			p.drop(k)
		}
	}
	p.signal()
}
