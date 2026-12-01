package findings

import (
	"testing"
	"time"

	"github.com/hariharanragothaman/amd-devops-world-2026/watcher/internal/detect"
)

func TestStoreLifecycle(t *testing.T) {
	s := NewStore()
	t0 := time.Unix(1_000_000, 0)
	stale := detect.Finding{Detector: "lease", Reason: "LeaseNotRenewed", Subject: "Lease workers/op", Summary: "v1"}
	stalled := detect.Finding{Detector: "queue", Reason: "QueueStalled", Subject: "Stream builds, group agents"}

	opened, resolved := s.Sync("lease", t0, []detect.Finding{stale})
	if len(opened) != 1 || len(resolved) != 0 {
		t.Fatalf("first report: opened %d, resolved %d", len(opened), len(resolved))
	}
	s.Sync("queue", t0, []detect.Finding{stalled})

	// Reported again: same record, refreshed, not reopened.
	stale.Summary = "v2"
	opened, _ = s.Sync("lease", t0.Add(2*time.Second), []detect.Finding{stale})
	if len(opened) != 0 {
		t.Fatalf("repeat report reopened the finding")
	}
	active, _ := s.Snapshot()
	if len(active) != 2 {
		t.Fatalf("want 2 active, got %d", len(active))
	}
	for _, rec := range active {
		if rec.Detector == "lease" && (rec.Summary != "v2" || !rec.FirstSeen.Equal(t0) || !rec.LastSeen.Equal(t0.Add(2*time.Second))) {
			t.Errorf("lease record not refreshed in place: %+v", rec)
		}
	}

	// The lease detector stops reporting. Only its finding resolves.
	_, resolved = s.Sync("lease", t0.Add(4*time.Second), nil)
	if len(resolved) != 1 || resolved[0].ResolvedAt == nil {
		t.Fatalf("want 1 resolved with a timestamp, got %+v", resolved)
	}
	active, history := s.Snapshot()
	if len(active) != 1 || active[0].Detector != "queue" {
		t.Fatalf("queue finding should be untouched, active = %+v", active)
	}
	if len(history) != 1 || history[0].Reason != "LeaseNotRenewed" {
		t.Fatalf("history = %+v", history)
	}
}

func TestStoreHistoryIsCapped(t *testing.T) {
	s := NewStore()
	t0 := time.Unix(1_000_000, 0)
	for i := range resolvedHistory + 5 {
		now := t0.Add(time.Duration(i) * time.Second)
		s.Sync("lease", now, []detect.Finding{{Detector: "lease", Reason: "LeaseNotRenewed", Subject: "x"}})
		s.Sync("lease", now, nil)
	}
	if _, history := s.Snapshot(); len(history) != resolvedHistory {
		t.Fatalf("history length = %d, want %d", len(history), resolvedHistory)
	}
}
