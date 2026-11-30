package detect

import (
	"context"
	"strings"
	"testing"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type fakeLeases struct{ leases []coordinationv1.Lease }

func (f *fakeLeases) ListLeases(context.Context, string) ([]coordinationv1.Lease, error) {
	return f.leases, nil
}

type fakePods map[string]PodStatus

func (f fakePods) Pod(_, name string) (PodStatus, bool)   { st, ok := f[name]; return st, ok }
func (f fakePods) PodNamed(name string) (PodStatus, bool) { st, ok := f[name]; return st, ok }

func lease(holder string, renew time.Time, durationSeconds int32) coordinationv1.Lease {
	rt := metav1.NewMicroTime(renew)
	return coordinationv1.Lease{
		ObjectMeta: metav1.ObjectMeta{Name: "op", Namespace: "workers"},
		Spec: coordinationv1.LeaseSpec{
			HolderIdentity:       &holder,
			RenewTime:            &rt,
			LeaseDurationSeconds: &durationSeconds,
		},
	}
}

var readyPod = PodStatus{Name: "op-1", Phase: "Running", Ready: true, ReadyContainers: 1, Containers: 1}

func newLeaseDetector(leases *fakeLeases, pods fakePods) *LeaseDetector {
	return &LeaseDetector{
		Leases: leases, Pods: pods, Namespaces: []string{"workers"},
		StaleAfterDurations: 1.5, HolderGoneAfter: 15 * time.Second,
	}
}

func evaluate(t *testing.T, d Detector, now time.Time) []Finding {
	t.Helper()
	found, err := d.Evaluate(context.Background(), now)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	return found
}

func TestLeaseRenewingIsQuiet(t *testing.T) {
	t0 := time.Unix(1_000_000, 0)
	leases := &fakeLeases{}
	d := newLeaseDetector(leases, fakePods{"op-1": readyPod})

	for i := range 30 {
		now := t0.Add(time.Duration(i) * 2 * time.Second)
		leases.leases = []coordinationv1.Lease{lease("op-1", now, 10)}
		if found := evaluate(t, d, now); len(found) != 0 {
			t.Fatalf("at +%ds: unexpected findings %+v", i*2, found)
		}
	}
}

func TestLeaseNotRenewedWhileHolderLooksHealthy(t *testing.T) {
	t0 := time.Unix(1_000_000, 0)
	leases := &fakeLeases{leases: []coordinationv1.Lease{lease("op-1", t0, 10)}}
	d := newLeaseDetector(leases, fakePods{"op-1": readyPod})

	if found := evaluate(t, d, t0); len(found) != 0 {
		t.Fatalf("first sight: unexpected findings %+v", found)
	}
	if found := evaluate(t, d, t0.Add(15*time.Second)); len(found) != 0 {
		t.Fatalf("at exactly 1.5 durations: unexpected findings %+v", found)
	}

	found := evaluate(t, d, t0.Add(16*time.Second))
	if len(found) != 1 || found[0].Reason != ReasonLeaseNotRenewed {
		t.Fatalf("want one %s, got %+v", ReasonLeaseNotRenewed, found)
	}
	// The point of the finding: the stale Lease sits next to a healthy pod.
	if got := evidence(found[0], "holder's pod"); !strings.Contains(got, "Running, Ready 1/1, 0 restarts") {
		t.Errorf("holder's pod evidence = %q, want the pod's healthy status", got)
	}

	// A renewal clears it.
	leases.leases = []coordinationv1.Lease{lease("op-1", t0.Add(17*time.Second), 10)}
	if found := evaluate(t, d, t0.Add(18*time.Second)); len(found) != 0 {
		t.Fatalf("after renewal: unexpected findings %+v", found)
	}
}

func TestLeaseStalenessUsesTheWatchersClock(t *testing.T) {
	t0 := time.Unix(1_000_000, 0)
	// renewTime is an hour old by the holder's clock. The watcher has only
	// just seen it, so it must not vouch for an hour of staleness.
	leases := &fakeLeases{leases: []coordinationv1.Lease{lease("op-1", t0.Add(-time.Hour), 10)}}
	d := newLeaseDetector(leases, fakePods{"op-1": readyPod})

	if found := evaluate(t, d, t0); len(found) != 0 {
		t.Fatalf("first sight of an old renewTime: unexpected findings %+v", found)
	}
	if found := evaluate(t, d, t0.Add(16*time.Second)); len(found) != 1 {
		t.Fatalf("after observing no change for 16s: want one finding, got %+v", found)
	}
}

func TestLeaseHolderGone(t *testing.T) {
	t0 := time.Unix(1_000_000, 0)
	leases := &fakeLeases{}
	d := newLeaseDetector(leases, fakePods{})

	// Something keeps renewing, but the named holder is not a pod.
	var found []Finding
	for i := range 8 {
		now := t0.Add(time.Duration(i) * 2 * time.Second)
		leases.leases = []coordinationv1.Lease{lease("op-0_3f9a", now, 10)}
		found = evaluate(t, d, now)
		if i*2 < 15 && len(found) != 0 {
			t.Fatalf("at +%ds, inside the grace period: unexpected findings %+v", i*2, found)
		}
	}
	found = evaluate(t, d, t0.Add(16*time.Second))
	if len(found) != 1 || found[0].Reason != ReasonLeaseHolderGone {
		t.Fatalf("want one %s, got %+v", ReasonLeaseHolderGone, found)
	}
}

func TestLeaseWithoutHolderIsIgnored(t *testing.T) {
	t0 := time.Unix(1_000_000, 0)
	leases := &fakeLeases{leases: []coordinationv1.Lease{lease("", t0, 10)}}
	d := newLeaseDetector(leases, fakePods{})

	evaluate(t, d, t0)
	if found := evaluate(t, d, t0.Add(time.Hour)); len(found) != 0 {
		t.Fatalf("released lease: unexpected findings %+v", found)
	}
}

func evidence(f Finding, key string) string {
	for _, e := range f.Evidence {
		if e.Key == key {
			return e.Value
		}
	}
	return ""
}
