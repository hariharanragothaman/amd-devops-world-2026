// Package detect infers stuck work from state the workers have to leave
// behind. Nothing in this package opens a connection to a worker.
package detect

import (
	"context"
	"time"
)

// Detector is one way of noticing that work has stopped.
type Detector interface {
	Name() string
	Evaluate(ctx context.Context, now time.Time) ([]Finding, error)
}

// Finding is one piece of stuck work, with the evidence that supports it.
type Finding struct {
	Detector string     `json:"detector"`
	Reason   string     `json:"reason"`
	Subject  string     `json:"subject"`
	Summary  string     `json:"summary"`
	Evidence []Evidence `json:"evidence"`
}

type Evidence struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// Signal is a reading a detector took on its last run, shown on the
// dashboard whether or not it amounts to a finding.
type Signal struct {
	Subject string `json:"subject"`
	Value   string `json:"value"`
	// Level is "ok", "warn" or "bad".
	Level string `json:"level"`
	// Number, when set, is plotted over time.
	Number *float64 `json:"number,omitempty"`
}

// Signaler is implemented by detectors that expose their latest readings.
type Signaler interface {
	Signals() []Signal
}

// PodLookup resolves a name found in left-behind state (a Lease holder, a
// queue consumer) to what the kubelet says about that pod.
type PodLookup interface {
	Pod(namespace, name string) (PodStatus, bool)
	PodNamed(name string) (PodStatus, bool)
}

const (
	LevelOK   = "ok"
	LevelWarn = "warn"
	LevelBad  = "bad"
)

// roundDuration renders a duration at a precision a person can read at a
// glance: tenths of a second below ten seconds, whole seconds above.
func roundDuration(d time.Duration) time.Duration {
	if d < 10*time.Second {
		return d.Round(100 * time.Millisecond)
	}
	return d.Round(time.Second)
}
