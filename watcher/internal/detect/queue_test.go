package detect

import (
	"context"
	"strings"
	"testing"
	"time"
)

type fakeStreams struct {
	groups  []GroupInfo
	pending []PendingEntry
}

func (f *fakeStreams) Groups(context.Context, string) ([]GroupInfo, error) { return f.groups, nil }
func (f *fakeStreams) OldestPending(context.Context, string, string, int64) ([]PendingEntry, error) {
	return f.pending, nil
}

func newQueueDetector(streams *fakeStreams) *QueueDetector {
	return &QueueDetector{
		Streams: streams,
		Pods:    fakePods{"agent-1": {Name: "agent-1", Phase: "Running", Ready: true, ReadyContainers: 1, Containers: 1}},
		Rules:   []QueueRule{{Stream: "builds", PendingIdleAfter: 10 * time.Second, LagWindow: 10 * time.Second, MinLag: 5}},
	}
}

func (f *fakeStreams) set(lag, pending int64, idle time.Duration) {
	f.groups = []GroupInfo{{Name: "agents", Lag: lag, Pending: pending}}
	f.pending = nil
	if pending > 0 {
		f.pending = []PendingEntry{{ID: "100-0", Consumer: "agent-1", Idle: idle, Deliveries: 1}}
	}
}

func TestQueueHealthyIsQuiet(t *testing.T) {
	t0 := time.Unix(1_000_000, 0)
	streams := &fakeStreams{}
	d := newQueueDetector(streams)

	// Lag flickers between 0 and 1 and the in-flight entry is always fresh.
	for i := range 30 {
		streams.set(int64(i%2), 1, 300*time.Millisecond)
		if found := evaluate(t, d, t0.Add(time.Duration(i)*2*time.Second)); len(found) != 0 {
			t.Fatalf("at +%ds: unexpected findings %+v", i*2, found)
		}
	}
}

func TestQueueStalledWhenEntryIdleAndLagGrowing(t *testing.T) {
	t0 := time.Unix(1_000_000, 0)
	streams := &fakeStreams{}
	d := newQueueDetector(streams)

	var found []Finding
	for i := range 7 {
		elapsed := time.Duration(i) * 2 * time.Second
		streams.set(int64(i), 1, elapsed)
		found = evaluate(t, d, t0.Add(elapsed))
		if elapsed < 10*time.Second && len(found) != 0 {
			t.Fatalf("at +%s, entry idle below threshold: unexpected findings %+v", elapsed, found)
		}
	}
	if len(found) != 1 || found[0].Reason != ReasonQueueStalled {
		t.Fatalf("want one %s, got %+v", ReasonQueueStalled, found)
	}
	if got := evidence(found[0], "consumer's pod"); !strings.Contains(got, "Running, Ready 1/1") {
		t.Errorf("consumer's pod evidence = %q, want the pod's healthy status", got)
	}
	if got := evidence(found[0], "lag"); !strings.Contains(got, "up from") {
		t.Errorf("lag evidence = %q, want growth over the window", got)
	}
}

func TestQueueSlowJobWithNoBacklogIsQuiet(t *testing.T) {
	t0 := time.Unix(1_000_000, 0)
	streams := &fakeStreams{}
	d := newQueueDetector(streams)

	// One long build, nothing waiting behind it: slow, not stalled.
	for i := range 20 {
		elapsed := time.Duration(i) * 2 * time.Second
		streams.set(0, 1, elapsed)
		if found := evaluate(t, d, t0.Add(elapsed)); len(found) != 0 {
			t.Fatalf("at +%s: unexpected findings %+v", elapsed, found)
		}
	}
}

func TestQueueStalledWhenBackedUpEvenIfLagIsFlat(t *testing.T) {
	t0 := time.Unix(1_000_000, 0)
	streams := &fakeStreams{}
	d := newQueueDetector(streams)

	// The producer has stopped, so lag is flat, but work is still waiting.
	for i := range 3 {
		streams.set(40, 1, time.Minute)
		found := evaluate(t, d, t0.Add(time.Duration(i)*2*time.Second))
		if len(found) != 1 {
			t.Fatalf("poll %d: want one finding, got %+v", i, found)
		}
	}
}

func TestQueueStalledWhenLagUnknown(t *testing.T) {
	streams := &fakeStreams{}
	d := newQueueDetector(streams)
	streams.set(-1, 1, time.Minute)
	if found := evaluate(t, d, time.Unix(1_000_000, 0)); len(found) != 1 {
		t.Fatalf("want one finding when lag is unknown and an entry is stuck, got %+v", found)
	}
}

func TestQueueMissingStreamIsQuiet(t *testing.T) {
	d := newQueueDetector(&fakeStreams{})
	if found := evaluate(t, d, time.Unix(1_000_000, 0)); len(found) != 0 {
		t.Fatalf("unexpected findings %+v", found)
	}
}
