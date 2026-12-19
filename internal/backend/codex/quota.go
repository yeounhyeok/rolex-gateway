package codex

import (
	"context"
	"time"

	"rolex/internal/backend"
)

type limitWindow struct {
	UsedPercent        *float64
	WindowDurationMins int
	ResetsAt           *int64
}

type accountLimits struct {
	LimitID            string
	Primary, Secondary limitWindow
}

func (l accountLimits) windows(now time.Time) backend.QuotaWindows {
	var q backend.QuotaWindows
	if l.LimitID != "codex" {
		return q
	}
	for _, v := range []limitWindow{l.Primary, l.Secondary} {
		if v.UsedPercent == nil {
			continue
		}
		var reset time.Time
		if v.ResetsAt != nil {
			reset = time.Unix(*v.ResetsAt, 0)
		}
		w := backend.Remaining(100-*v.UsedPercent, reset)
		if !w.Valid(now) {
			continue
		}
		switch v.WindowDurationMins {
		case 300:
			q.FiveHour = w
		case 10080:
			q.Week = w
		default:
			continue
		}
		q.Observed = now
	}
	return q
}

// Use an independent read-only RPC; never touch an active conversation.
func (cfg Config) Quota(ctx context.Context) backend.QuotaWindows {
	if cfg.Identity == "" {
		return backend.QuotaWindows{}
	}
	c, err := cfg.start(ctx)
	if err != nil {
		return backend.QuotaWindows{}
	}
	defer c.close()
	stop := context.AfterFunc(ctx, c.kill)
	defer stop()
	var resp struct {
		RateLimits          accountLimits
		RateLimitsByLimitId map[string]accountLimits
	}
	if c.identity() != cfg.Identity {
		return backend.QuotaWindows{Notice: "로그인 확인 필요"}
	}
	err = c.call("account/rateLimits/read", obj{}, &resp)
	if err == errUnauthorized {
		if !cfg.renew(c) {
			return backend.QuotaWindows{Notice: "인증 확인 필요"}
		}
		err = c.call("account/rateLimits/read", obj{}, &resp)
	}
	if err != nil {
		return backend.QuotaWindows{}
	}
	if v, ok := resp.RateLimitsByLimitId["codex"]; ok {
		resp.RateLimits = v
	}
	return resp.RateLimits.windows(time.Now())
}
