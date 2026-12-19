package backend

import "time"

// Remaining is a percentage, not utilization or a token estimate.
// The zero value means that this window was not reported.
type QuotaWindow struct {
	Remaining float64
	Reset     time.Time
	Known     bool
}

func Remaining(percent float64, reset time.Time) QuotaWindow {
	if !(percent >= 0 && percent <= 100) {
		return QuotaWindow{}
	}
	return QuotaWindow{Remaining: percent, Reset: reset, Known: true}
}

func (w QuotaWindow) Valid(at time.Time) bool {
	return w.Known && (w.Reset.IsZero() || w.Reset.After(at))
}

type QuotaWindows struct {
	FiveHour, Week QuotaWindow
	Observed       time.Time
	Notice         string // fixed local status only, never provider text
}

type QuotaReport struct {
	Claude          [2]QuotaWindows
	Codex           QuotaWindows
	Gemini, Partner QuotaWindows
}
