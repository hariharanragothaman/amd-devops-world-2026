package detect

import (
	"context"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

type fakeObjects struct{ objects []unstructured.Unstructured }

func (f *fakeObjects) ListObjects(context.Context, schema.GroupVersionResource, string) ([]unstructured.Unstructured, error) {
	return f.objects, nil
}

func widget(name string, generation, observed int64) unstructured.Unstructured {
	obj := unstructured.Unstructured{Object: map[string]any{}}
	obj.SetName(name)
	obj.SetGeneration(generation)
	if observed > 0 {
		_ = unstructured.SetNestedField(obj.Object, observed, "status", "observedGeneration")
	}
	return obj
}

func newProgressDetector(objects *fakeObjects) *ProgressDetector {
	return &ProgressDetector{
		Objects: objects, Namespaces: []string{"workers"},
		Rules: []ProgressRule{{Group: "shop.example.com", Version: "v1", Resource: "widgets", StuckAfter: 20 * time.Second}},
	}
}

func TestProgressFlagsSpecNobodyObserved(t *testing.T) {
	t0 := time.Unix(1_000_000, 0)
	objects := &fakeObjects{objects: []unstructured.Unstructured{widget("a", 1, 1), widget("b", 1, 0)}}
	d := newProgressDetector(objects)

	if found := evaluate(t, d, t0); len(found) != 0 {
		t.Fatalf("first sight: unexpected findings %+v", found)
	}
	if found := evaluate(t, d, t0.Add(18*time.Second)); len(found) != 0 {
		t.Fatalf("inside threshold: unexpected findings %+v", found)
	}
	found := evaluate(t, d, t0.Add(20*time.Second))
	if len(found) != 1 || found[0].Reason != ReasonSpecNotObserved {
		t.Fatalf("want one %s, got %+v", ReasonSpecNotObserved, found)
	}
	if !strings.Contains(found[0].Summary, "b") || evidence(found[0], "b") == "" {
		t.Errorf("finding should name the waiting object: %+v", found[0])
	}
	if got := evidence(found[0], "objects up to date"); got != "1 of 2" {
		t.Errorf("objects up to date = %q, want \"1 of 2\"", got)
	}

	objects.objects = []unstructured.Unstructured{widget("a", 1, 1), widget("b", 1, 1)}
	if found := evaluate(t, d, t0.Add(22*time.Second)); len(found) != 0 {
		t.Fatalf("after the controller caught up: unexpected findings %+v", found)
	}
}

func TestProgressBusyControllerIsQuiet(t *testing.T) {
	t0 := time.Unix(1_000_000, 0)
	objects := &fakeObjects{}
	d := newProgressDetector(objects)

	// The spec is edited every two seconds and the controller is always one
	// generation behind. It is behind, but it is moving.
	for i := range 30 {
		gen := int64(i + 2)
		objects.objects = []unstructured.Unstructured{widget("a", gen, gen-1)}
		if found := evaluate(t, d, t0.Add(time.Duration(i)*2*time.Second)); len(found) != 0 {
			t.Fatalf("at +%ds: unexpected findings %+v", i*2, found)
		}
	}
}
