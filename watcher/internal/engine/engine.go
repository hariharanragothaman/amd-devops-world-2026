// Package engine runs the detectors on an interval and holds the result.
package engine

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/hariharanragothaman/amd-devops-world-2026/watcher/internal/detect"
	"github.com/hariharanragothaman/amd-devops-world-2026/watcher/internal/findings"
)

const (
	detectorTimeout = 3 * time.Second
	// seriesLength is how many polls of each numeric signal are kept for
	// the dashboard's sparklines.
	seriesLength = 90
)

// DetectorStatus says whether a detector could look, which is a different
// question from whether it found anything.
type DetectorStatus struct {
	Name        string     `json:"name"`
	LastRun     *time.Time `json:"lastRun,omitempty"`
	LastSuccess *time.Time `json:"lastSuccess,omitempty"`
	Error       string     `json:"error,omitempty"`
	Errors      int        `json:"errors"`
}

// State is everything the dashboard and the JSON API show.
type State struct {
	Now          time.Time          `json:"now"`
	LastPoll     *time.Time         `json:"lastPoll,omitempty"`
	PollInterval string             `json:"pollInterval"`
	Namespaces   []string           `json:"namespaces"`
	Pods         []detect.PodStatus `json:"pods"`
	PodsError    string             `json:"podsError,omitempty"`
	Signals      []detect.Signal    `json:"signals"`
	// Series holds recent values of each numeric signal, oldest first,
	// keyed by the signal's subject.
	Series    map[string][]float64 `json:"series"`
	Active    []findings.Record    `json:"active"`
	Resolved  []findings.Record    `json:"resolved"`
	Detectors []DetectorStatus     `json:"detectors"`
}

type Engine struct {
	Interval   time.Duration
	Namespaces []string
	Pods       *detect.PodIndex
	Detectors  []detect.Detector
	Store      *findings.Store
	Log        *slog.Logger

	mu        sync.RWMutex
	lastPoll  *time.Time
	podsError string
	status    map[string]*DetectorStatus
	series    map[string][]float64
}

// Run polls until ctx is cancelled.
func (e *Engine) Run(ctx context.Context) {
	e.mu.Lock()
	e.status = map[string]*DetectorStatus{}
	for _, d := range e.Detectors {
		e.status[d.Name()] = &DetectorStatus{Name: d.Name()}
	}
	e.mu.Unlock()

	ticker := time.NewTicker(e.Interval)
	defer ticker.Stop()
	for {
		e.poll(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (e *Engine) poll(ctx context.Context) {
	now := time.Now()

	// Detectors resolve names to pods. If the pod snapshot cannot be
	// refreshed, running them would turn "could not look" into findings, so
	// the whole poll is skipped and the last results stand.
	podsCtx, cancel := context.WithTimeout(ctx, detectorTimeout)
	err := e.Pods.Refresh(podsCtx)
	cancel()
	if err != nil {
		e.Log.Error("pod snapshot failed, skipping poll", "error", err)
		e.mu.Lock()
		e.podsError = err.Error()
		e.mu.Unlock()
		return
	}

	for _, d := range e.Detectors {
		dctx, cancel := context.WithTimeout(ctx, detectorTimeout)
		found, err := d.Evaluate(dctx, now)
		cancel()

		e.mu.Lock()
		st := e.status[d.Name()]
		st.LastRun = &now
		if err != nil {
			st.Error = err.Error()
			st.Errors++
		} else {
			st.Error = ""
			st.LastSuccess = &now
		}
		e.mu.Unlock()

		if err != nil {
			e.Log.Error("detector failed, keeping its last findings", "detector", d.Name(), "error", err)
			continue
		}
		opened, resolved := e.Store.Sync(d.Name(), now, found)
		for _, rec := range opened {
			e.Log.Warn("finding opened", "detector", rec.Detector, "reason", rec.Reason, "subject", rec.Subject, "summary", rec.Summary)
		}
		for _, rec := range resolved {
			e.Log.Info("finding resolved", "detector", rec.Detector, "reason", rec.Reason, "subject", rec.Subject,
				"after", rec.ResolvedAt.Sub(rec.FirstSeen).Round(time.Second).String())
		}
	}

	signals := e.signals()

	e.mu.Lock()
	defer e.mu.Unlock()
	e.lastPoll = &now
	e.podsError = ""

	if e.series == nil {
		e.series = map[string][]float64{}
	}
	current := map[string]bool{}
	for _, s := range signals {
		if s.Number == nil {
			continue
		}
		current[s.Subject] = true
		values := append(e.series[s.Subject], *s.Number)
		if len(values) > seriesLength {
			values = values[len(values)-seriesLength:]
		}
		e.series[s.Subject] = values
	}
	for subject := range e.series {
		if !current[subject] {
			delete(e.series, subject)
		}
	}
}

func (e *Engine) signals() []detect.Signal {
	signals := []detect.Signal{}
	for _, d := range e.Detectors {
		if s, ok := d.(detect.Signaler); ok {
			signals = append(signals, s.Signals()...)
		}
	}
	return signals
}

func (e *Engine) State() State {
	active, resolved := e.Store.Snapshot()
	signals := e.signals()

	e.mu.RLock()
	defer e.mu.RUnlock()
	detectors := make([]DetectorStatus, 0, len(e.Detectors))
	for _, d := range e.Detectors {
		if st, ok := e.status[d.Name()]; ok {
			detectors = append(detectors, *st)
		}
	}
	series := make(map[string][]float64, len(e.series))
	for subject, values := range e.series {
		series[subject] = append([]float64(nil), values...)
	}
	return State{
		Now:          time.Now(),
		LastPoll:     e.lastPoll,
		PollInterval: e.Interval.String(),
		Namespaces:   e.Namespaces,
		Pods:         e.Pods.List(),
		PodsError:    e.podsError,
		Signals:      signals,
		Series:       series,
		Active:       active,
		Resolved:     resolved,
		Detectors:    detectors,
	}
}
