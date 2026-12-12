// Package monitor publishes the latest host observation to concurrent readers.
package monitor

import (
	"context"
	"log/slog"
	"sort"
	"sync/atomic"
	"time"
)

type Build struct {
	ID             string    `json:"id"`
	Source         string    `json:"source"`
	FirstSeenAt    time.Time `json:"first_seen_at"`
	ElapsedSeconds *float64  `json:"elapsed_seconds,omitempty"`
	DerivationHash string    `json:"derivation_hash,omitempty"`
	Name           string    `json:"name,omitempty"`
}

type Snapshot struct {
	Status        string    `json:"status"`
	ObservedAt    time.Time `json:"observed_at,omitzero"`
	LastSuccessAt time.Time `json:"last_success_at,omitzero"`
	Builds        []Build   `json:"builds"`
}

type Collector interface {
	Collect(context.Context) ([]Build, error)
}

type State struct {
	latest atomic.Pointer[Snapshot]
	maxAge time.Duration
}

func New(maxAge time.Duration) *State {
	s := &State{maxAge: maxAge}
	s.latest.Store(&Snapshot{Status: "starting", Builds: []Build{}})
	return s
}

func (s *State) Snapshot() Snapshot {
	result := *s.latest.Load()
	if !result.ObservedAt.IsZero() && time.Since(result.ObservedAt) > s.maxAge {
		result.Status = "stale"
		result.Builds = []Build{}
	}
	return result
}

func (s *State) Run(ctx context.Context, collector Collector, interval time.Duration, logger *slog.Logger) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	firstSeen := make(map[string]time.Time)
	var lastSuccess time.Time
	var lastError string
	for ctx.Err() == nil {
		observedAt := time.Now()
		builds, err := collector.Collect(ctx)
		if ctx.Err() != nil {
			return
		}
		nextSeen := make(map[string]time.Time, len(builds))
		for i := range builds {
			id := builds[i].ID
			seen, ok := firstSeen[id]
			if !ok {
				seen = observedAt
			}
			builds[i].FirstSeenAt = seen
			nextSeen[id] = seen
		}
		firstSeen = nextSeen
		sort.Slice(builds, func(i, j int) bool { return builds[i].ID < builds[j].ID })
		if builds == nil {
			builds = []Build{}
		}
		status := "ok"
		if err != nil {
			status = "unavailable"
			if err.Error() != lastError {
				lastError = err.Error()
				logger.Warn("build observation incomplete", "error", err)
			}
		} else {
			lastSuccess = observedAt
			if lastError != "" {
				logger.Info("build observation recovered")
				lastError = ""
			}
		}
		s.latest.Store(&Snapshot{Status: status, ObservedAt: observedAt, LastSuccessAt: lastSuccess, Builds: builds})

		select {
		case <-ticker.C:
		case <-ctx.Done():
			return
		}
	}
}
