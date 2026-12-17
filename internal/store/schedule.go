package store

import (
	"context"
	"errors"
	"rolex/internal/telegram"
	"strings"
	"time"
)

// Occurrence is supplied by a trusted schedule resolver, never by a chat message.
// One UTC instant per stable job ID: edits, owner changes and restarts cannot
// change that idempotency key. This gate runs no timer and grants no authority.
type Occurrence struct {
	ID, Revision string
	Due          time.Time
	Target       telegram.Scope
}

// Fence must represent an external exclusive scheduler handoff held through
// work, NOT a PID check. No production fence is installed in this release.
type ScheduleFence interface{ Held(Occurrence) bool }

var ErrScheduleHeld = errors.New("schedule held or previously attempted")

func (s *Store) RunOnce(ctx context.Context, o Occurrence, fence ScheduleFence, acl func() telegram.Policy, run func(context.Context, Occurrence) error) error {
	if strings.TrimSpace(o.ID) == "" || strings.TrimSpace(o.Revision) == "" || o.Due.IsZero() || o.Due.After(time.Now()) || fence == nil || acl == nil || run == nil {
		return ErrScheduleHeld
	}
	valid := func() bool { return ctx.Err() == nil && fence.Held(o) && acl().Allows(o.Target, true) }
	if !valid() {
		return ErrScheduleHeld
	}
	instant := o.Due.UTC().Format(time.RFC3339Nano)
	r, err := s.db.ExecContext(ctx, `INSERT INTO scheduled_runs(job_id,due,revision,scope,state) VALUES(?,?,?,?,'running') ON CONFLICT(job_id,due) DO NOTHING`, o.ID, instant, o.Revision, o.Target.Key())
	if err != nil {
		return err
	}
	if n, e := r.RowsAffected(); e != nil || n != 1 {
		return ErrScheduleHeld
	}
	state, execErr := "blocked", ErrScheduleHeld
	if valid() {
		execErr = run(ctx, o)
		state = "unknown"
		if execErr == nil && valid() {
			state = "done"
		} else if execErr == nil {
			execErr = ErrScheduleHeld
		}
	}
	r, err = s.db.Exec(`UPDATE scheduled_runs SET state=? WHERE job_id=? AND due=? AND state='running'`, state, o.ID, instant)
	if err != nil {
		return err
	}
	if n, e := r.RowsAffected(); e != nil || n != 1 {
		return Stale
	}
	return execErr
}
