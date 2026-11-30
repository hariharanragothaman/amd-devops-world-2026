package detect

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

type fakeGit struct {
	rev Revision
	err error
}

func (f *fakeGit) Head(context.Context, string, string, string) (Revision, error) {
	return f.rev, f.err
}

func (f *fakeGit) commit(hash, subject, banner string) {
	f.rev = Revision{Hash: hash, Subject: subject, Files: map[string][]byte{
		"flags/feature-flags.yaml": []byte(fmt.Sprintf(`apiVersion: v1
kind: ConfigMap
metadata:
  name: feature-flags
data:
  holiday_banner: %q
`, banner)),
	}}
}

type fakeLive struct {
	objects map[string]*unstructured.Unstructured
	writes  int
}

func (f *fakeLive) GetObject(_ context.Context, _ schema.GroupVersionResource, namespace, name string) (*unstructured.Unstructured, error) {
	return f.objects[namespace+"/"+name], nil
}

// apply stands in for the sync controller writing the live object.
func (f *fakeLive) apply(banner string, at time.Time) {
	f.writes++
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"data":       map[string]any{"holiday_banner": banner, "added_in_cluster": "yes"},
	}}
	obj.SetName("feature-flags")
	obj.SetNamespace("workers")
	obj.SetResourceVersion(fmt.Sprint(f.writes))
	when := metav1.NewTime(at)
	obj.SetManagedFields([]metav1.ManagedFieldsEntry{{Manager: "config-syncer", Time: &when}})
	if f.objects == nil {
		f.objects = map[string]*unstructured.Unstructured{}
	}
	f.objects["workers/feature-flags"] = obj
}

type fakePodList []PodStatus

func (f fakePodList) List() []PodStatus { return f }

func newGitOpsDetector(git *fakeGit, live *fakeLive) *GitOpsDetector {
	return &GitOpsDetector{
		Git:  git,
		Live: live,
		Pods: fakePodList{{Name: "config-syncer-abc-123", Phase: "Running", Ready: true, ReadyContainers: 1, Containers: 1}},
		Rules: []GitRule{{
			Name: "shop-config", URL: "git://example/shop-config.git", Branch: "main", Path: "flags",
			Kind: "ConfigMap", Version: "v1", Resource: "configmaps", Namespace: "workers",
			NotAppliedAfter: 15 * time.Second,
		}},
	}
}

func TestGitOpsInSyncIsQuiet(t *testing.T) {
	t0 := time.Unix(1_000_000, 0)
	git, live := &fakeGit{}, &fakeLive{}
	git.commit("1111111aaaa", "initial flags", "off")
	live.apply("off", t0)
	d := newGitOpsDetector(git, live)

	// The live object carries a key Git does not set. That is not a
	// difference.
	for i := range 30 {
		if found := evaluate(t, d, t0.Add(time.Duration(i)*2*time.Second)); len(found) != 0 {
			t.Fatalf("at +%ds: unexpected findings %+v", i*2, found)
		}
	}
	if got := d.Signals(); len(got) != 1 || got[0].Level != LevelOK || !strings.Contains(got[0].Value, "1 of 1 applied") {
		t.Errorf("signal = %+v, want ok with \"1 of 1 applied\"", got)
	}
}

func TestGitOpsCommitNobodyApplied(t *testing.T) {
	t0 := time.Unix(1_000_000, 0)
	git, live := &fakeGit{}, &fakeLive{}
	git.commit("1111111aaaa", "initial flags", "off")
	live.apply("off", t0.Add(-time.Minute))
	d := newGitOpsDetector(git, live)
	evaluate(t, d, t0)

	git.commit("2222222bbbb", "turn on the holiday banner", "on")
	if found := evaluate(t, d, t0.Add(2*time.Second)); len(found) != 0 {
		t.Fatalf("first sight of the commit: unexpected findings %+v", found)
	}
	if found := evaluate(t, d, t0.Add(16*time.Second)); len(found) != 0 {
		t.Fatalf("inside threshold: unexpected findings %+v", found)
	}
	found := evaluate(t, d, t0.Add(18*time.Second))
	if len(found) != 1 || found[0].Reason != ReasonGitNotApplied {
		t.Fatalf("want one %s, got %+v", ReasonGitNotApplied, found)
	}
	f := found[0]
	if !strings.Contains(f.Summary, "2222222") || !strings.Contains(f.Summary, "feature-flags") {
		t.Errorf("summary should name the object and the commit: %q", f.Summary)
	}
	if got := evidence(f, "commit"); got != `2222222 "turn on the holiday banner"` {
		t.Errorf("commit evidence = %q", got)
	}
	if got := evidence(f, "feature-flags"); got != `data.holiday_banner is "off", Git says "on"` {
		t.Errorf("difference evidence = %q", got)
	}
	if got := evidence(f, "last write to feature-flags"); !strings.HasPrefix(got, "config-syncer, ") {
		t.Errorf("last write evidence = %q", got)
	}
	if got := evidence(f, "writer's pod"); got != "Running, Ready 1/1, 0 restarts" {
		t.Errorf("writer's pod evidence = %q", got)
	}

	live.apply("on", t0.Add(20*time.Second))
	if found := evaluate(t, d, t0.Add(20*time.Second)); len(found) != 0 {
		t.Fatalf("after the commit was applied: unexpected findings %+v", found)
	}
}

func TestGitOpsBusySyncerIsQuiet(t *testing.T) {
	t0 := time.Unix(1_000_000, 0)
	git, live := &fakeGit{}, &fakeLive{}
	d := newGitOpsDetector(git, live)

	// A commit lands every two seconds and the syncer is always one commit
	// behind. It is behind, but it is moving.
	for i := range 30 {
		now := t0.Add(time.Duration(i) * 2 * time.Second)
		git.commit(fmt.Sprintf("%07d", i+1), "flip", fmt.Sprint(i+1))
		live.apply(fmt.Sprint(i), now)
		if found := evaluate(t, d, now); len(found) != 0 {
			t.Fatalf("at +%ds: unexpected findings %+v", i*2, found)
		}
	}
}

func TestGitOpsObjectMissingFromCluster(t *testing.T) {
	t0 := time.Unix(1_000_000, 0)
	git, live := &fakeGit{}, &fakeLive{}
	git.commit("1111111aaaa", "initial flags", "off")
	d := newGitOpsDetector(git, live)

	evaluate(t, d, t0)
	found := evaluate(t, d, t0.Add(15*time.Second))
	if len(found) != 1 || evidence(found[0], "feature-flags") != "does not exist in the cluster" {
		t.Fatalf("want one finding for a missing object, got %+v", found)
	}
}

func TestGitOpsCannotReadGitIsAnErrorNotAFinding(t *testing.T) {
	git, live := &fakeGit{err: errors.New("connection refused")}, &fakeLive{}
	d := newGitOpsDetector(git, live)
	if _, err := d.Evaluate(context.Background(), time.Unix(1_000_000, 0)); err == nil {
		t.Fatal("want an error when Git cannot be read")
	}
}

func TestGitOpsUnexpectedKindIsAnError(t *testing.T) {
	git, live := &fakeGit{}, &fakeLive{}
	git.rev = Revision{Hash: "1111111aaaa", Files: map[string][]byte{
		"flags/deploy.yaml": []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: shop\n"),
	}}
	d := newGitOpsDetector(git, live)
	_, err := d.Evaluate(context.Background(), time.Unix(1_000_000, 0))
	if err == nil || !strings.Contains(err.Error(), "ConfigMap only") {
		t.Fatalf("want an error naming the kind this rule compares, got %v", err)
	}
}

func TestDiffAgainstLiveComparesNumbersByValue(t *testing.T) {
	want := &unstructured.Unstructured{Object: map[string]any{
		"kind": "Widget",
		"spec": map[string]any{"size": float64(3), "color": "red"},
	}}
	live := &unstructured.Unstructured{Object: map[string]any{
		"kind": "Widget",
		"spec": map[string]any{"size": int64(3), "color": "blue", "defaulted": true},
	}}
	got := diffAgainstLive(want, live)
	if len(got) != 1 || got[0] != `spec.color is "blue", Git says "red"` {
		t.Errorf("diffs = %q, want only the color", got)
	}
}
