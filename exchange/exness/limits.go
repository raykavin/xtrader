package exness

import (
	"context"
	"sync"
	"time"
)

// RateLimit is a limit of requests in a window.
type RateLimit struct {
	Limit         int `json:"limit"`
	WindowSeconds int `json:"window_seconds"`
}

// MethodLimits are the limits of one operation of the REST API.
type MethodLimits struct {
	OperationID string     `json:"api_operation_id"`
	HTTPMethod  string     `json:"http_method"`
	Path        string     `json:"path"`
	RateLimit   *RateLimit `json:"rate_limit,omitempty"`
	Limits      *struct {
		MaxCandlesPerRequest int `json:"max_candles_per_request"`
		HistoryRangeDays     int `json:"history_range_days"`
		HistoryAgeDays       int `json:"history_age_days"`
	} `json:"limits,omitempty"`
}

// Limits is the answer of the limits of the account (only what is used).
type Limits struct {
	Limits struct {
		REST struct {
			GlobalAccountRate *RateLimit     `json:"global_account_rate"`
			Methods           []MethodLimits `json:"methods"`
		} `json:"rest"`
	} `json:"limits"`
}

// MaxCandles returns the most candles a request of the candles may ask, 0
// when not told.
func (l Limits) MaxCandles() int {
	for _, method := range l.Limits.REST.Methods {
		if method.Path == pathCandles && method.Limits != nil {
			return method.Limits.MaxCandlesPerRequest
		}
	}
	return 0
}

// limiter counts the requests sent, by account and by operation, in their
// windows, as the API asks (the limits not hard-coded: read from the API).
// Without limits loaded, nothing waits.
type limiter struct {
	now func() time.Time

	mu      sync.Mutex
	global  *window
	methods map[string]*window
}

// window is the requests sent in a sliding window.
type window struct {
	limit int
	span  time.Duration
	sent  []time.Time
}

func newLimiter(now func() time.Time) *limiter {
	return &limiter{now: now, methods: map[string]*window{}}
}

// set applies the limits of the account.
func (l *limiter) set(limits Limits) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if rate := limits.Limits.REST.GlobalAccountRate; rate != nil && rate.Limit > 0 && rate.WindowSeconds > 0 {
		l.global = &window{limit: rate.Limit, span: time.Duration(rate.WindowSeconds) * time.Second}
	}
	for _, method := range limits.Limits.REST.Methods {
		if rate := method.RateLimit; rate != nil && rate.Limit > 0 && rate.WindowSeconds > 0 {
			l.methods[method.HTTPMethod+" "+method.Path] = &window{limit: rate.Limit,
				span: time.Duration(rate.WindowSeconds) * time.Second}
		}
	}
}

// wait waits until a request of the operation fits its windows, then counts
// it.
func (l *limiter) wait(ctx context.Context, method, template string) error {
	for {
		delay := l.reserve(method + " " + template)
		if delay <= 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}

// reserve counts a request when it fits, or returns how long to wait.
func (l *limiter) reserve(key string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	windows := []*window{l.global, l.methods[key]}
	var delay time.Duration
	for _, w := range windows {
		if w == nil {
			continue
		}
		w.trim(now)
		if len(w.sent) >= w.limit {
			if wait := w.sent[0].Add(w.span).Sub(now); wait > delay {
				delay = wait
			}
		}
	}
	if delay > 0 {
		return delay
	}
	for _, w := range windows {
		if w != nil {
			w.sent = append(w.sent, now)
		}
	}
	return 0
}

func (w *window) trim(now time.Time) {
	i := 0
	for i < len(w.sent) && now.Sub(w.sent[i]) >= w.span {
		i++
	}
	w.sent = w.sent[i:]
}
