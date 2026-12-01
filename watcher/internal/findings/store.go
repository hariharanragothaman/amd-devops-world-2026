// Package findings keeps what the detectors currently assert, and a short
// history of what they have stopped asserting.
package findings

import (
	"sort"
	"sync"
	"time"

	"github.com/hariharanragothaman/amd-devops-world-2026/watcher/internal/detect"
)

const resolvedHistory = 20

// Record is a finding with its lifetime.
type Record struct {
	detect.Finding
	ID         string     `json:"id"`
	FirstSeen  time.Time  `json:"firstSeen"`
	LastSeen   time.Time  `json:"lastSeen"`
	ResolvedAt *time.Time `json:"resolvedAt,omitempty"`
}

type Store struct {
	mu       sync.RWMutex
	active   map[string]*Record
	resolved []Record // newest first
}

func NewStore() *Store {
	return &Store{active: map[string]*Record{}}
}

// Sync replaces one detector's active findings with what it reported on a
// successful run. It returns the findings that opened and that resolved.
// Do not call it for a run that failed: a detector that could not look has
// not seen the problem go away.
func (s *Store) Sync(detector string, now time.Time, current []detect.Finding) (opened, resolved []Record) {
	s.mu.Lock()
	defer s.mu.Unlock()

	reported := map[string]bool{}
	for _, f := range current {
		id := f.Detector + "/" + f.Reason + "/" + f.Subject
		reported[id] = true
		if rec, ok := s.active[id]; ok {
			rec.Finding = f
			rec.LastSeen = now
			continue
		}
		rec := &Record{Finding: f, ID: id, FirstSeen: now, LastSeen: now}
		s.active[id] = rec
		opened = append(opened, *rec)
	}

	for id, rec := range s.active {
		if rec.Detector != detector || reported[id] {
			continue
		}
		at := now
		rec.ResolvedAt = &at
		resolved = append(resolved, *rec)
		delete(s.active, id)
	}
	if len(resolved) > 0 {
		s.resolved = append(append([]Record(nil), resolved...), s.resolved...)
		if len(s.resolved) > resolvedHistory {
			s.resolved = s.resolved[:resolvedHistory]
		}
	}
	return opened, resolved
}

// Snapshot returns active findings and recently resolved findings, each
// newest first, so whatever just changed is at the top.
func (s *Store) Snapshot() (active, resolved []Record) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	active = make([]Record, 0, len(s.active))
	for _, rec := range s.active {
		active = append(active, *rec)
	}
	sort.Slice(active, func(i, j int) bool {
		if !active[i].FirstSeen.Equal(active[j].FirstSeen) {
			return active[i].FirstSeen.After(active[j].FirstSeen)
		}
		return active[i].ID < active[j].ID
	})
	return active, append([]Record{}, s.resolved...)
}
