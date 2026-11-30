package detect

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

const (
	ReasonLeaseNotRenewed = "LeaseNotRenewed"
	ReasonLeaseHolderGone = "LeaseHolderGone"
)

// LeaseLister reads Leases. It is the detector's whole view of the apiserver.
type LeaseLister interface {
	ListLeases(ctx context.Context, namespace string) ([]coordinationv1.Lease, error)
}

// KubeLeases lists Leases through client-go.
type KubeLeases struct{ Client kubernetes.Interface }

func (k KubeLeases) ListLeases(ctx context.Context, namespace string) ([]coordinationv1.Lease, error) {
	list, err := k.Client.CoordinationV1().Leases(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	return list.Items, nil
}

// LeaseDetector flags Leases that a holder has stopped renewing, and Leases
// whose holder is no longer a pod.
//
// A leader has to renew its Lease to keep working, so the Lease is a record
// of progress the worker cannot avoid leaving. Staleness is measured on the
// watcher's clock, from when the watcher last saw the record change, so the
// holder's clock is not trusted either.
type LeaseDetector struct {
	Leases              LeaseLister
	Pods                PodLookup
	Namespaces          []string
	StaleAfterDurations float64
	HolderGoneAfter     time.Duration

	mu      sync.Mutex
	seen    map[string]*leaseState
	signals []Signal
}

type leaseState struct {
	holder             string
	renewTime          time.Time // as written by the holder
	changedAt          time.Time // when the watcher saw holder or renewTime change
	holderMissingSince time.Time // zero while the holder resolves to a pod
}

func (d *LeaseDetector) Name() string { return "lease" }

func (d *LeaseDetector) Signals() []Signal {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]Signal(nil), d.signals...)
}

func (d *LeaseDetector) Evaluate(ctx context.Context, now time.Time) ([]Finding, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.seen == nil {
		d.seen = map[string]*leaseState{}
	}

	var findings []Finding
	var signals []Signal
	present := map[string]bool{}

	for _, ns := range d.Namespaces {
		leases, err := d.Leases.ListLeases(ctx, ns)
		if err != nil {
			return nil, fmt.Errorf("list leases in %s: %w", ns, err)
		}
		for i := range leases {
			lease := &leases[i]
			spec := lease.Spec
			// A Lease nobody claims to hold is not stuck work.
			if spec.HolderIdentity == nil || *spec.HolderIdentity == "" ||
				spec.RenewTime == nil || spec.LeaseDurationSeconds == nil {
				continue
			}
			key := ns + "/" + lease.Name
			present[key] = true

			holder := *spec.HolderIdentity
			duration := time.Duration(*spec.LeaseDurationSeconds) * time.Second
			staleAfter := time.Duration(float64(duration) * d.StaleAfterDurations)

			st := d.observe(key, holder, spec.RenewTime.Time, now)
			sinceRenewal := now.Sub(st.changedAt)

			pod, podFound := d.Pods.Pod(ns, holderPodName(holder))
			switch {
			case podFound:
				st.holderMissingSince = time.Time{}
			case st.holderMissingSince.IsZero():
				st.holderMissingSince = now
			}
			holderGone := !podFound && now.Sub(st.holderMissingSince) >= d.HolderGoneAfter
			stale := sinceRenewal > staleAfter

			subject := "Lease " + key
			switch {
			case holderGone:
				findings = append(findings, Finding{
					Detector: d.Name(),
					Reason:   ReasonLeaseHolderGone,
					Subject:  subject,
					Summary: fmt.Sprintf("Held by %s, which has not been a pod in %s for %s. Nobody is doing this work.",
						holder, ns, roundDuration(now.Sub(st.holderMissingSince))),
					Evidence: []Evidence{
						{"holder's pod", "not found"},
						{"last renewal seen", roundDuration(sinceRenewal).String() + " ago"},
						{"lease duration", duration.String()},
					},
				})
			case stale:
				findings = append(findings, Finding{
					Detector: d.Name(),
					Reason:   ReasonLeaseNotRenewed,
					Subject:  subject,
					Summary: fmt.Sprintf("Held by %s, not renewed for %s. The lease duration is %s.",
						holder, roundDuration(sinceRenewal), duration),
					Evidence: []Evidence{
						{"holder's pod", describePod(pod, podFound)},
						{"last renewal seen", roundDuration(sinceRenewal).String() + " ago"},
						{"renewTime on the Lease", spec.RenewTime.Time.UTC().Format(time.RFC3339)},
					},
				})
			}

			level := LevelOK
			switch {
			case holderGone || stale:
				level = LevelBad
			case sinceRenewal > duration:
				level = LevelWarn
			}
			signals = append(signals, Signal{
				Subject: subject,
				Value:   fmt.Sprintf("renewed %s ago, lease duration %s", roundDuration(sinceRenewal), duration),
				Level:   level,
			})
		}
	}

	for key := range d.seen {
		if !present[key] {
			delete(d.seen, key)
		}
	}
	d.signals = signals
	return findings, nil
}

// observe records when the watcher last saw this Lease change hands or get
// renewed. On first sight the clock starts at now: the watcher only vouches
// for what it has seen itself.
func (d *LeaseDetector) observe(key, holder string, renewTime, now time.Time) *leaseState {
	st, ok := d.seen[key]
	if !ok {
		st = &leaseState{}
		d.seen[key] = st
	}
	if !ok || st.holder != holder || !st.renewTime.Equal(renewTime) {
		st.holder = holder
		st.renewTime = renewTime
		st.changedAt = now
	}
	return st
}

// holderPodName extracts the pod name from a holder identity. client-go
// identities are the pod name, optionally followed by "_" and a unique id.
func holderPodName(holder string) string {
	name, _, _ := strings.Cut(holder, "_")
	return name
}

func describePod(pod PodStatus, found bool) string {
	if !found {
		return "not found"
	}
	return pod.Describe()
}
