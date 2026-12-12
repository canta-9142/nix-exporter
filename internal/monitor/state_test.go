package monitor

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"
)

type observation struct {
	builds []Build
	err    error
}

type testCollector chan observation

func (c testCollector) Collect(ctx context.Context) ([]Build, error) {
	select {
	case sample := <-c:
		return sample.builds, sample.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestStateReplacesSnapshots(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	s := New(time.Minute)
	input := make(testCollector, 1)
	if s.Snapshot().Status != "starting" {
		t.Fatal("expected starting status")
	}
	go s.Run(ctx, input, time.Millisecond, slog.New(slog.NewTextHandler(io.Discard, nil)))

	input <- observation{builds: []Build{{ID: "first"}}}
	first := waitFor(t, s, func(s Snapshot) bool { return s.Status == "ok" && len(s.Builds) == 1 })
	input <- observation{builds: []Build{{ID: "first"}}, err: errors.New("partial scan")}
	failed := waitFor(t, s, func(s Snapshot) bool { return s.Status == "unavailable" })
	if failed.LastSuccessAt != first.LastSuccessAt || failed.Builds[0].FirstSeenAt != first.Builds[0].FirstSeenAt {
		t.Fatal("partial snapshot changed previous success time or observed build identity")
	}

	input <- observation{}
	empty := waitFor(t, s, func(s Snapshot) bool { return s.Status == "ok" && len(s.Builds) == 0 })
	if empty.Builds == nil || !empty.LastSuccessAt.After(first.LastSuccessAt) {
		t.Fatal("failed to publish a fresh empty snapshot")
	}
}

func TestStaleSnapshotHidesOldBuilds(t *testing.T) {
	s := New(time.Second)
	past := time.Now().Add(-time.Minute)
	s.latest.Store(&Snapshot{Status: "ok", ObservedAt: past, LastSuccessAt: past, Builds: []Build{{ID: "old"}}})
	snapshot := s.Snapshot()
	if snapshot.Status != "stale" || len(snapshot.Builds) != 0 || snapshot.LastSuccessAt != past {
		t.Fatalf("unexpected stale snapshot: %+v", snapshot)
	}
}

func waitFor(t *testing.T, state *State, match func(Snapshot) bool) Snapshot {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		snapshot := state.Snapshot()
		if match(snapshot) {
			return snapshot
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("snapshot condition not reached: %+v", state.Snapshot())
	return Snapshot{}
}
