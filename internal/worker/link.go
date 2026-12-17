// Package worker separates the Telegram front end from the native process owner.
// The worker alone holds the store lock. Every client connection is disposable.
package worker

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"rolex/internal/gateway"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"sync"
	"syscall"
	"time"
)

var ErrLink = errors.New("worker request not confirmed")

type request struct {
	Op     string
	Update telegram.Update
}
type response struct {
	State    string
	Action   store.Action
	Delivery store.Delivery
}
type ack struct{ ID int64 }
type Client struct{ Path string }

func (c Client) call(ctx context.Context, r request, send gateway.Sender) (store.Action, error) {
	var empty store.Action
	if !filepath.IsAbs(c.Path) {
		return empty, ErrLink
	}
	conn, e := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", c.Path)
	if e != nil {
		return empty, ErrLink
	}
	defer conn.Close()
	if !sameUID(conn) {
		return empty, ErrLink
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	conn.SetDeadline(time.Now().Add(40 * time.Second))
	enc := json.NewEncoder(conn)
	dec := json.NewDecoder(io.LimitReader(conn, 8<<20))
	if enc.Encode(r) != nil {
		return empty, ErrLink
	}
	var a response
	if dec.Decode(&a) != nil {
		return empty, ErrLink
	}
	switch a.State {
	case "accepted":
		if r.Op == "ingest" || r.Op == "consume" {
			return a.Action, nil
		}
	case "denied":
		return empty, telegram.Denied
	case "empty":
		return empty, sql.ErrNoRows
	case "send":
		if r.Op != "deliver" || send == nil {
			return empty, ErrLink
		}
		sctx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		id, e := send(sctx, a.Delivery)
		if e != nil || id <= 0 {
			id = 0
		}
		if enc.Encode(ack{id}) != nil {
			return empty, ErrLink
		}
		var end response
		if dec.Decode(&end) != nil || end.State != "committed" || id == 0 {
			return empty, ErrLink
		}
		return empty, nil
	}
	return empty, ErrLink
}
func (c Client) ConsumeContext(ctx context.Context, u telegram.Update) (store.Action, error) {
	return c.call(ctx, request{"consume", u}, nil)
}
func (c Client) IngestContext(ctx context.Context, u telegram.Update) (store.Action, error) {
	return c.call(ctx, request{"ingest", u}, nil)
}
func (c Client) Ingest(u telegram.Update) (store.Action, error) {
	return c.IngestContext(context.Background(), u)
}
func (c Client) Deliver(ctx context.Context, send gateway.Sender) error {
	if send == nil {
		return ErrLink
	}
	_, e := c.call(ctx, request{Op: "deliver"}, send)
	return e
}
func sameUID(c net.Conn) bool {
	u, ok := c.(*net.UnixConn)
	if !ok {
		return false
	}
	raw, e := u.SyscallConn()
	if e != nil {
		return false
	}
	pass := false
	e = raw.Control(func(fd uintptr) {
		cred, err := syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
		pass = err == nil && cred.Uid == uint32(os.Geteuid())
	})
	return e == nil && pass
}
func handle(ctx context.Context, c net.Conn, g *gateway.Engine, wake func()) {
	defer c.Close()
	if !sameUID(c) {
		return
	}
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	dec := json.NewDecoder(io.LimitReader(c, 1<<20))
	enc := json.NewEncoder(c)
	var r request
	if dec.Decode(&r) != nil {
		return
	}
	result := response{State: "failed"}
	switch r.Op {
	case "ping":
		result.State = "ready"
	case "ingest", "consume":
		ingest := g.Ingest
		if r.Op == "consume" {
			ingest = g.Consume
		}
		a, e := ingest(r.Update)
		if e == nil {
			result.State = "accepted"
			result.Action = a
			if !a.Ignored && !a.Duplicate {
				wake()
			}
		} else if errors.Is(e, telegram.Denied) {
			result.State = "denied"
		}
	case "deliver":
		c.SetDeadline(time.Now().Add(35 * time.Second))
		sent := false
		e := g.Deliver(ctx, func(_ context.Context, d store.Delivery) (int64, error) {
			sent = true
			if enc.Encode(response{State: "send", Delivery: d}) != nil {
				return 0, ErrLink
			}
			var a ack
			if dec.Decode(&a) != nil || a.ID <= 0 {
				return 0, ErrLink
			}
			return a.ID, nil
		})
		if e == nil && sent {
			result.State = "committed"
		} else if e == nil || errors.Is(e, sql.ErrNoRows) {
			result.State = "empty"
		}
	}
	enc.Encode(result)
}

// Serve requires the exclusive Store owner. Socket removal is limited to the
// fixed endpoint inside that owner's private state directory.
func Serve(ctx context.Context, dir string, g *gateway.Engine, ready chan<- struct{}) error {
	st, e := os.Lstat(dir)
	real, er := filepath.EvalSymlinks(dir)
	if e != nil || er != nil || !filepath.IsAbs(dir) || real != dir || !st.IsDir() || st.Mode().Perm()&0077 != 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return ErrLink
	}
	path := filepath.Join(dir, "worker.sock")
	if f, e := os.Lstat(path); e == nil {
		if f.Mode()&os.ModeSocket == 0 || f.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
			return ErrLink
		}
		old, err := net.DialTimeout("unix", path, time.Second)
		if err == nil {
			old.Close()
			return ErrLink
		}
		if !errors.Is(err, syscall.ECONNREFUSED) || os.Remove(path) != nil {
			return ErrLink
		}
	} else if !os.IsNotExist(e) {
		return ErrLink
	}
	l, e := net.Listen("unix", path)
	if e != nil {
		return e
	}
	defer l.Close()
	if os.Chmod(path, 0600) != nil {
		return ErrLink
	}
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer func() { cancel(); l.Close(); wg.Wait(); stop() }()
	pulses := [2]chan struct{}{make(chan struct{}, 1), make(chan struct{}, 1)}
	wake := func() {
		for _, ch := range pulses {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
	}
	for i, kind := range []store.Lane{store.Chat, store.Jobs} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				e := g.WorkLane(ctx, kind)
				if e == nil {
					continue
				}
				if !errors.Is(e, sql.ErrNoRows) {
					select {
					case <-ctx.Done():
						return
					case <-time.After(time.Second):
					}
					continue
				}
				select {
				case <-ctx.Done():
					return
				case <-pulses[i]:
				case <-time.After(5 * time.Second):
				}
			}
		}()
	}
	if ready != nil {
		close(ready)
	}
	slots := make(chan struct{}, 16)
	for {
		c, e := l.Accept()
		if e != nil {
			if ctx.Err() != nil {
				return nil
			}
			return e
		}
		select {
		case slots <- struct{}{}:
			wg.Add(1)
			go func() { defer wg.Done(); defer func() { <-slots }(); handle(ctx, c, g, wake) }()
		default:
			c.Close()
		}
	}
}
