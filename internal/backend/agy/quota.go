package agy

import (
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"time"

	"rolex/internal/backend"
)

// The CLI reports remaining fractions and separate Gemini and partner pools.
// Never forward free-form provider text or IDs to Telegram.
func parseQuota(data []byte, now time.Time) (gemini, partner backend.QuotaWindows) {
	var result struct {
		Status  string
		Command struct {
			Name string
			Data struct {
				Groups []struct {
					Buckets []struct {
						ID, Window string
						Fraction   *float64 `json:"remaining_fraction"`
						Reset      string   `json:"reset_time"`
					}
				}
			}
		}
	}
	if json.Unmarshal(data, &result) != nil || result.Status != "SUCCESS" || result.Command.Name != "usage" {
		return
	}
	for _, g := range result.Command.Data.Groups {
		for _, b := range g.Buckets {
			if b.Fraction == nil {
				continue
			}
			var reset time.Time
			if b.Reset != "" {
				v, e := time.Parse(time.RFC3339, b.Reset)
				if e != nil {
					continue
				}
				reset = v
			}
			w := backend.Remaining(*b.Fraction*100, reset)
			if !w.Valid(now) {
				continue
			}
			var q *backend.QuotaWindows
			switch b.ID {
			case "gemini-" + b.Window:
				q = &gemini
			case "3p-" + b.Window:
				q = &partner
			default:
				continue
			}
			switch b.Window {
			case "5h":
				q.FiveHour = w
			case "weekly":
				q.Week = w
			default:
				continue
			}
			q.Observed = now
		}
	}
	return
}

func (cfg Config) Quota(ctx context.Context) (gemini, partner backend.QuotaWindows) {
	if cfg.Identity == "" || cfg.Identity != identity(cfg.Home) || Blocked(cfg.Home) || !filepath.IsAbs(cfg.Binary) || !filepath.IsAbs(cfg.Dir) {
		return
	}
	cmd := exec.CommandContext(ctx, cfg.Binary, "usage", "--json")
	cmd.Dir, cmd.Env = cfg.Dir, cfg.env()
	cmd.WaitDelay = time.Second
	data, e := cmd.Output()
	if e != nil {
		if ctx.Err() == nil && !Blocked(cfg.Home) {
			status := exec.CommandContext(ctx, cfg.Binary, "login", "--status")
			status.Dir, status.Env = cfg.Dir, cfg.env()
			status.WaitDelay = time.Second
			if err, ok := status.Run().(*exec.ExitError); ok && err.ExitCode() == 1 {
				gemini.Notice = "로그인 확인 필요"
				partner.Notice = gemini.Notice
			}
		}
		return
	}
	return parseQuota(data, time.Now())
}
