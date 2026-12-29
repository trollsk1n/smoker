package engine

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/trollsk1n/smoker/internal/project"
)

// pacer keeps the requests of the whole run within the limits of the server.
type pacer struct {
	mu   sync.Mutex
	sent map[string][]time.Time // rule and its key -> when the last requests go
}

// reserve takes a place for the request and returns how long to wait for it.
func (p *pacer) reserve(now time.Time, keys []string, rules []project.Rate) time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	at := now
	for i, rule := range rules {
		// The request may go when the N-th one before it leaves the window.
		if list := p.sent[keys[i]]; len(list) >= rule.Times {
			if free := list[len(list)-rule.Times].Add(time.Duration(rule.Per)); free.After(at) {
				at = free
			}
		}
	}
	for i, rule := range rules {
		list := append(p.sent[keys[i]], at)
		slices.SortFunc(list, time.Time.Compare)
		p.sent[keys[i]] = list[max(0, len(list)-rule.Times):]
	}
	return at.Sub(now)
}

// pace waits for the turn of the request.
func (r *caseRun) pace(ctx context.Context, vars *scope, method, route string) (time.Duration, error) {
	var keys []string
	var rules []project.Rate
	for i, rule := range r.engine.project.Limits.Rate {
		if !slices.ContainsFunc(rule.Match, func(p string) bool { return matches(p, method, route) }) {
			continue
		}
		key, err := vars.text(rule.By)
		if err != nil {
			return 0, fmt.Errorf("limits.rate: %w", err)
		}
		keys, rules = append(keys, fmt.Sprint(i, " ", key)), append(rules, rule)
	}
	wait := r.engine.pacer.reserve(time.Now(), keys, rules)
	if wait <= 0 {
		return 0, nil
	}
	select {
	case <-time.After(wait):
		return wait, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}
