package detect

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
)

const ReasonSpecNotObserved = "SpecNotObserved"

// ObjectLister reads custom resources. It is the detector's whole view of
// what a controller was asked to do and what it says it has done.
type ObjectLister interface {
	ListObjects(ctx context.Context, gvr schema.GroupVersionResource, namespace string) ([]unstructured.Unstructured, error)
}

// KubeObjects lists objects through the dynamic client.
type KubeObjects struct{ Client dynamic.Interface }

func (k KubeObjects) ListObjects(ctx context.Context, gvr schema.GroupVersionResource, namespace string) ([]unstructured.Unstructured, error) {
	list, err := k.Client.Resource(gvr).Namespace(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	return list.Items, nil
}

// ProgressRule says how long a spec change may go unobserved.
type ProgressRule struct {
	Group      string
	Version    string
	Resource   string
	StuckAfter time.Duration
}

// ProgressDetector flags objects whose metadata.generation has stayed ahead
// of status.observedGeneration.
//
// The apiserver bumps generation on every spec change, and a controller has
// to write observedGeneration to say it acted, so the gap between the two is
// a record of progress the controller cannot avoid leaving.
type ProgressDetector struct {
	Objects    ObjectLister
	Namespaces []string
	Rules      []ProgressRule

	mu      sync.Mutex
	behind  map[string]*behindState
	signals []Signal
}

type behindState struct {
	observed int64
	since    time.Time // watcher's clock; restarts whenever the controller advances
}

func (d *ProgressDetector) Name() string { return "progress" }

func (d *ProgressDetector) Signals() []Signal {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]Signal(nil), d.signals...)
}

func (d *ProgressDetector) Evaluate(ctx context.Context, now time.Time) ([]Finding, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.behind == nil {
		d.behind = map[string]*behindState{}
	}

	var findings []Finding
	var signals []Signal
	present := map[string]bool{}

	for _, rule := range d.Rules {
		gvr := schema.GroupVersionResource{Group: rule.Group, Version: rule.Version, Resource: rule.Resource}
		kind := rule.Resource
		if rule.Group != "" {
			kind += "." + rule.Group
		}
		for _, ns := range d.Namespaces {
			objects, err := d.Objects.ListObjects(ctx, gvr, ns)
			if err != nil {
				return nil, fmt.Errorf("list %s in %s: %w", kind, ns, err)
			}

			type waiting struct {
				name                 string
				generation, observed int64
				wait                 time.Duration
			}
			var stuck []waiting
			var longest time.Duration
			waitingCount := 0

			for i := range objects {
				obj := &objects[i]
				generation := obj.GetGeneration()
				observed, _, _ := unstructured.NestedInt64(obj.Object, "status", "observedGeneration")
				key := kind + "/" + ns + "/" + obj.GetName()
				if observed >= generation {
					continue
				}
				present[key] = true
				waitingCount++

				st, ok := d.behind[key]
				if !ok || st.observed != observed {
					st = &behindState{observed: observed, since: now}
					d.behind[key] = st
				}
				wait := now.Sub(st.since)
				if wait > longest {
					longest = wait
				}
				if wait >= rule.StuckAfter {
					stuck = append(stuck, waiting{obj.GetName(), generation, observed, wait})
				}
			}

			subject := fmt.Sprintf("%s in %s", kind, ns)
			if len(stuck) > 0 {
				sort.Slice(stuck, func(i, j int) bool { return stuck[i].wait > stuck[j].wait })
				evidence := make([]Evidence, 0, len(stuck)+1)
				names := make([]string, 0, len(stuck))
				for _, w := range stuck {
					names = append(names, w.name)
					evidence = append(evidence, Evidence{w.name,
						fmt.Sprintf("generation %d, observed %d, waiting %s", w.generation, w.observed, roundDuration(w.wait))})
				}
				evidence = append(evidence, Evidence{"objects up to date", fmt.Sprintf("%d of %d", len(objects)-waitingCount, len(objects))})
				findings = append(findings, Finding{
					Detector: d.Name(),
					Reason:   ReasonSpecNotObserved,
					Subject:  subject,
					Summary: fmt.Sprintf("%s: the spec changed %s ago and the controller has not recorded acting on it.",
						strings.Join(names, ", "), roundDuration(stuck[0].wait)),
					Evidence: evidence,
				})
			}

			level := LevelOK
			value := fmt.Sprintf("%d of %d observed", len(objects)-waitingCount, len(objects))
			switch {
			case len(stuck) > 0:
				level = LevelBad
				value += fmt.Sprintf(", longest wait %s", roundDuration(longest))
			case waitingCount > 0:
				value += fmt.Sprintf(", longest wait %s", roundDuration(longest))
			}
			signals = append(signals, Signal{Subject: subject, Value: value, Level: level})
		}
	}

	for key := range d.behind {
		if !present[key] {
			delete(d.behind, key)
		}
	}
	d.signals = signals
	return findings, nil
}
