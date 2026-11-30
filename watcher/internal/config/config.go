// Package config loads the watcher's rules. The rules live in a ConfigMap in
// the watcher's own namespace; no worker has a copy.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"sigs.k8s.io/yaml"
)

// Duration is a time.Duration written as a string such as "10s".
type Duration time.Duration

func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("duration must be a string such as \"10s\": %w", err)
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

func (d Duration) Std() time.Duration { return time.Duration(d) }

type Rules struct {
	// PollInterval is how often every detector runs.
	PollInterval Duration `json:"pollInterval"`
	// Namespaces are where the watched workers run. Their pods are listed
	// for the dashboard and used to resolve Lease holders and queue
	// consumers to pods.
	Namespaces []string `json:"namespaces"`

	Lease    LeaseRules    `json:"lease"`
	Queue    QueueRules    `json:"queue"`
	Progress ProgressRules `json:"progress"`
	GitOps   GitOpsRules   `json:"gitops"`
}

type LeaseRules struct {
	// StaleAfterDurations flags a Lease that has not been renewed for this
	// many multiples of its own leaseDurationSeconds.
	StaleAfterDurations float64 `json:"staleAfterDurations"`
	// HolderGoneAfter flags a Lease whose holder has resolved to no pod for
	// this long.
	HolderGoneAfter Duration `json:"holderGoneAfter"`
}

type QueueRules struct {
	Streams []StreamRule `json:"streams"`
}

type StreamRule struct {
	Stream string `json:"stream"`
	// PendingIdleAfter is how long a claimed entry may go without an ack.
	PendingIdleAfter Duration `json:"pendingIdleAfter"`
	// LagWindow is the period over which lag must have grown.
	LagWindow Duration `json:"lagWindow"`
	// MinLag flags a stuck entry regardless of growth once lag reaches it.
	MinLag int64 `json:"minLag"`
}

type ProgressRules struct {
	Resources []ResourceRule `json:"resources"`
}

type ResourceRule struct {
	Group    string `json:"group"`
	Version  string `json:"version"`
	Resource string `json:"resource"`
	// StuckAfter is how long metadata.generation may stay ahead of
	// status.observedGeneration.
	StuckAfter Duration `json:"stuckAfter"`
}

type GitOpsRules struct {
	Sources []GitSourceRule `json:"sources"`
}

// GitSourceRule compares the manifests in one directory of a Git branch with
// the live objects of one kind.
type GitSourceRule struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	Branch string `json:"branch"`
	Path   string `json:"path"`

	Kind     string `json:"kind"`
	Group    string `json:"group"`
	Version  string `json:"version"`
	Resource string `json:"resource"`
	// Namespace is used for manifests that do not set one.
	Namespace string `json:"namespace"`

	// NotAppliedAfter is how long a live object may stay different from
	// the manifest at the branch head without anything writing to it.
	NotAppliedAfter Duration `json:"notAppliedAfter"`
}

func Load(path string) (*Rules, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	rules := &Rules{}
	if err := yaml.UnmarshalStrict(raw, rules); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	rules.applyDefaults()
	return rules, rules.validate()
}

func (r *Rules) applyDefaults() {
	if r.PollInterval == 0 {
		r.PollInterval = Duration(2 * time.Second)
	}
	if r.Lease.StaleAfterDurations == 0 {
		// A healthy handover can take one lease duration plus the
		// candidate's retry jitter, so anything under 2 risks flagging an
		// ordinary rolling restart.
		r.Lease.StaleAfterDurations = 2
	}
	if r.Lease.HolderGoneAfter == 0 {
		r.Lease.HolderGoneAfter = Duration(15 * time.Second)
	}
	for i := range r.Queue.Streams {
		s := &r.Queue.Streams[i]
		if s.PendingIdleAfter == 0 {
			s.PendingIdleAfter = Duration(10 * time.Second)
		}
		if s.LagWindow == 0 {
			s.LagWindow = Duration(10 * time.Second)
		}
		if s.MinLag == 0 {
			s.MinLag = 5
		}
	}
	for i := range r.Progress.Resources {
		if r.Progress.Resources[i].StuckAfter == 0 {
			r.Progress.Resources[i].StuckAfter = Duration(20 * time.Second)
		}
	}
	for i := range r.GitOps.Sources {
		s := &r.GitOps.Sources[i]
		if s.Branch == "" {
			s.Branch = "main"
		}
		if s.Version == "" {
			s.Version = "v1"
		}
		if s.NotAppliedAfter == 0 {
			s.NotAppliedAfter = Duration(15 * time.Second)
		}
	}
}

func (r *Rules) validate() error {
	var errs []error
	if len(r.Namespaces) == 0 {
		errs = append(errs, errors.New("namespaces: list at least one namespace to watch"))
	}
	if r.PollInterval.Std() < 500*time.Millisecond {
		errs = append(errs, errors.New("pollInterval: must be at least 500ms"))
	}
	if r.Lease.StaleAfterDurations < 1 {
		errs = append(errs, errors.New("lease.staleAfterDurations: must be at least 1"))
	}
	for i, s := range r.Queue.Streams {
		if s.Stream == "" {
			errs = append(errs, fmt.Errorf("queue.streams[%d].stream: required", i))
		}
	}
	for i, res := range r.Progress.Resources {
		if res.Version == "" || res.Resource == "" {
			errs = append(errs, fmt.Errorf("progress.resources[%d]: version and resource are required", i))
		}
	}
	for i, s := range r.GitOps.Sources {
		if s.Name == "" || s.URL == "" || s.Path == "" {
			errs = append(errs, fmt.Errorf("gitops.sources[%d]: name, url and path are required", i))
		}
		if s.Kind == "" || s.Resource == "" || s.Namespace == "" {
			errs = append(errs, fmt.Errorf("gitops.sources[%d]: kind, resource and namespace are required", i))
		}
	}
	return errors.Join(errs...)
}
