package detect

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

const ReasonQueueStalled = "QueueStalled"

// StreamReader is the detector's whole view of the queue: two read commands.
type StreamReader interface {
	// Groups returns the consumer groups on a stream, or none if the stream
	// does not exist yet.
	Groups(ctx context.Context, stream string) ([]GroupInfo, error)
	// OldestPending returns up to count claimed, unacked entries, oldest first.
	OldestPending(ctx context.Context, stream, group string, count int64) ([]PendingEntry, error)
}

type GroupInfo struct {
	Name    string
	Pending int64
	// Lag is the number of entries not yet delivered to the group, or -1
	// when Redis cannot determine it.
	Lag int64
}

type PendingEntry struct {
	ID         string
	Consumer   string
	Idle       time.Duration
	Deliveries int64
}

// RedisStreams reads consumer group state with XINFO GROUPS and XPENDING.
type RedisStreams struct{ Client *redis.Client }

func (r RedisStreams) Groups(ctx context.Context, stream string) ([]GroupInfo, error) {
	groups, err := r.Client.XInfoGroups(ctx, stream).Result()
	if err != nil {
		if strings.Contains(err.Error(), "no such key") {
			return nil, nil
		}
		return nil, err
	}
	out := make([]GroupInfo, 0, len(groups))
	for _, g := range groups {
		out = append(out, GroupInfo{Name: g.Name, Pending: g.Pending, Lag: g.Lag})
	}
	return out, nil
}

func (r RedisStreams) OldestPending(ctx context.Context, stream, group string, count int64) ([]PendingEntry, error) {
	entries, err := r.Client.XPendingExt(ctx, &redis.XPendingExtArgs{
		Stream: stream, Group: group, Start: "-", End: "+", Count: count,
	}).Result()
	if err != nil {
		return nil, err
	}
	out := make([]PendingEntry, 0, len(entries))
	for _, e := range entries {
		out = append(out, PendingEntry{ID: e.ID, Consumer: e.Consumer, Idle: e.Idle, Deliveries: e.RetryCount})
	}
	return out, nil
}

// QueueRule says when a consumer group counts as stalled.
type QueueRule struct {
	Stream           string
	PendingIdleAfter time.Duration
	LagWindow        time.Duration
	MinLag           int64
}

// QueueDetector flags a consumer group that has claimed work it is not
// finishing while more work arrives.
//
// A worker has to claim an entry to build it and ack it to be given the next
// one, so the group's pending list and lag are a record of progress the
// worker cannot avoid leaving.
type QueueDetector struct {
	Streams StreamReader
	Pods    PodLookup
	Rules   []QueueRule

	mu      sync.Mutex
	history map[string][]lagSample
	signals []Signal
}

type lagSample struct {
	at  time.Time
	lag int64
}

func (d *QueueDetector) Name() string { return "queue" }

func (d *QueueDetector) Signals() []Signal {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]Signal(nil), d.signals...)
}

func (d *QueueDetector) Evaluate(ctx context.Context, now time.Time) ([]Finding, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.history == nil {
		d.history = map[string][]lagSample{}
	}

	var findings []Finding
	var signals []Signal

	for _, rule := range d.Rules {
		groups, err := d.Streams.Groups(ctx, rule.Stream)
		if err != nil {
			return nil, fmt.Errorf("read groups on stream %s: %w", rule.Stream, err)
		}
		for _, g := range groups {
			pending, err := d.Streams.OldestPending(ctx, rule.Stream, g.Name, 10)
			if err != nil {
				return nil, fmt.Errorf("read pending on stream %s group %s: %w", rule.Stream, g.Name, err)
			}

			key := rule.Stream + "/" + g.Name
			samples := trimSamples(append(d.history[key], lagSample{now, g.Lag}), now.Add(-rule.LagWindow))
			d.history[key] = samples
			lagBefore := samples[0].lag
			span := now.Sub(samples[0].at)

			var stuck *PendingEntry
			for i := range pending {
				if stuck == nil || pending[i].Idle > stuck.Idle {
					stuck = &pending[i]
				}
			}
			idleTooLong := stuck != nil && stuck.Idle >= rule.PendingIdleAfter
			lagKnown := g.Lag >= 0 && lagBefore >= 0
			growing := lagKnown && g.Lag > lagBefore
			backedUp := g.Lag >= rule.MinLag
			stalled := idleTooLong && (growing || backedUp || !lagKnown)

			subject := fmt.Sprintf("Stream %s, group %s", rule.Stream, g.Name)
			if stalled {
				consumerPod, found := d.Pods.PodNamed(stuck.Consumer)
				summary := fmt.Sprintf("%s claimed entry %s %s ago and has not acked it.",
					stuck.Consumer, stuck.ID, roundDuration(stuck.Idle))
				if growing || backedUp {
					summary += " Work is queueing behind it."
				}
				findings = append(findings, Finding{
					Detector: d.Name(),
					Reason:   ReasonQueueStalled,
					Subject:  subject,
					Summary:  summary,
					Evidence: []Evidence{
						{"consumer's pod", describePod(consumerPod, found)},
						{"lag", describeLag(g.Lag, lagBefore, span, lagKnown)},
						{"pending", fmt.Sprintf("%d claimed, not acked", g.Pending)},
						{"deliveries of this entry", fmt.Sprint(stuck.Deliveries)},
					},
				})
			}

			level := LevelOK
			switch {
			case stalled:
				level = LevelBad
			case idleTooLong:
				level = LevelWarn
			}
			value := fmt.Sprintf("lag %s, %d pending", lagString(g.Lag), g.Pending)
			if stuck != nil {
				value += fmt.Sprintf(", oldest idle %s", roundDuration(stuck.Idle))
			}
			sig := Signal{Subject: subject, Value: value, Level: level}
			if g.Lag >= 0 {
				n := float64(g.Lag)
				sig.Number = &n
			}
			signals = append(signals, sig)
		}
	}

	d.signals = signals
	return findings, nil
}

// trimSamples drops samples older than cutoff, always keeping the newest.
func trimSamples(samples []lagSample, cutoff time.Time) []lagSample {
	i := 0
	for i < len(samples)-1 && samples[i].at.Before(cutoff) {
		i++
	}
	return samples[i:]
}

func lagString(lag int64) string {
	if lag < 0 {
		return "unknown"
	}
	return fmt.Sprint(lag)
}

func describeLag(lag, before int64, span time.Duration, known bool) string {
	switch {
	case !known:
		return "cannot be determined"
	case lag > before:
		return fmt.Sprintf("%d waiting, up from %d in %s", lag, before, roundDuration(span))
	default:
		return fmt.Sprintf("%d waiting", lag)
	}
}
