package detect

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/yaml"
)

const ReasonGitNotApplied = "GitNotApplied"

// Revision is the desired state at the head of a branch.
type Revision struct {
	Hash    string
	Subject string
	// Files are the manifests under the rule's path, keyed by their path in
	// the repository.
	Files map[string][]byte
}

// GitReader reads a branch head. It is the detector's view of what was
// asked for.
type GitReader interface {
	Head(ctx context.Context, url, branch, dir string) (Revision, error)
}

// LiveReader reads one object from the cluster. It is the detector's view of
// what was done. GetObject returns nil when the object does not exist.
type LiveReader interface {
	GetObject(ctx context.Context, gvr schema.GroupVersionResource, namespace, name string) (*unstructured.Unstructured, error)
}

// KubeLive reads objects through the dynamic client.
type KubeLive struct{ Client dynamic.Interface }

func (k KubeLive) GetObject(ctx context.Context, gvr schema.GroupVersionResource, namespace, name string) (*unstructured.Unstructured, error) {
	obj, err := k.Client.Resource(gvr).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	return obj, err
}

// PodLister lists the pods in the watched namespaces.
type PodLister interface {
	List() []PodStatus
}

// GitRule names a directory of manifests and how long the cluster may lag
// behind it. Every manifest must be of the one kind named here, one object
// per file.
type GitRule struct {
	Name   string
	URL    string
	Branch string
	Path   string

	Kind     string
	Group    string
	Version  string
	Resource string
	// Namespace is used for manifests that do not set one.
	Namespace string

	NotAppliedAfter time.Duration
}

// GitOpsDetector flags live objects that have stayed different from the
// manifest at the head of a Git branch.
//
// A sync controller reports "synced" about itself. Git and the apiserver are
// two records it does not get to phrase: one holds what was asked for, the
// other what exists. Comparing them needs nothing from the controller.
//
// Only fields present in the manifest are compared, and metadata is ignored,
// so defaults and annotations added in the cluster are not differences.
type GitOpsDetector struct {
	Git   GitReader
	Live  LiveReader
	Pods  PodLister
	Rules []GitRule

	mu        sync.Mutex
	differing map[string]*differingState
	signals   []Signal
}

type differingState struct {
	resourceVersion string
	since           time.Time // watcher's clock; restarts whenever the live object is written
}

func (d *GitOpsDetector) Name() string { return "gitops" }

func (d *GitOpsDetector) Signals() []Signal {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]Signal(nil), d.signals...)
}

func (d *GitOpsDetector) Evaluate(ctx context.Context, now time.Time) ([]Finding, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.differing == nil {
		d.differing = map[string]*differingState{}
	}

	var findings []Finding
	var signals []Signal
	present := map[string]bool{}

	for _, rule := range d.Rules {
		subject := fmt.Sprintf("Git %s@%s", rule.Name, rule.Branch)

		rev, err := d.Git.Head(ctx, rule.URL, rule.Branch, rule.Path)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", subject, err)
		}
		desired, err := parseManifests(rev.Files, rule.Kind)
		if err != nil {
			return nil, fmt.Errorf("%s at %s: %w", subject, shortHash(rev.Hash), err)
		}
		gvr := schema.GroupVersionResource{Group: rule.Group, Version: rule.Version, Resource: rule.Resource}

		type behind struct {
			name  string
			diffs []string
			wait  time.Duration
			live  *unstructured.Unstructured
		}
		var stuck []behind
		var longest time.Duration
		matching := 0

		for _, want := range desired {
			namespace := want.GetNamespace()
			if namespace == "" {
				namespace = rule.Namespace
			}
			live, err := d.Live.GetObject(ctx, gvr, namespace, want.GetName())
			if err != nil {
				return nil, fmt.Errorf("get %s %s/%s: %w", rule.Kind, namespace, want.GetName(), err)
			}
			diffs := diffAgainstLive(want, live)
			key := rule.Name + "/" + rule.Kind + "/" + namespace + "/" + want.GetName()
			if len(diffs) == 0 {
				matching++
				continue
			}
			present[key] = true

			resourceVersion := ""
			if live != nil {
				resourceVersion = live.GetResourceVersion()
			}
			st, ok := d.differing[key]
			if !ok || st.resourceVersion != resourceVersion {
				// Different, but something just wrote the object: whoever
				// applies this repository is still moving.
				st = &differingState{resourceVersion: resourceVersion, since: now}
				d.differing[key] = st
			}
			wait := now.Sub(st.since)
			if wait > longest {
				longest = wait
			}
			if wait >= rule.NotAppliedAfter {
				stuck = append(stuck, behind{want.GetName(), diffs, wait, live})
			}
		}

		if len(stuck) > 0 {
			sort.Slice(stuck, func(i, j int) bool { return stuck[i].wait > stuck[j].wait })
			names := make([]string, 0, len(stuck))
			evidence := []Evidence{{"commit", fmt.Sprintf("%s %q", shortHash(rev.Hash), rev.Subject)}}
			for _, b := range stuck {
				names = append(names, b.name)
				evidence = append(evidence, Evidence{b.name, summarizeDiffs(b.diffs)})
			}
			if manager, when, ok := lastWrite(stuck[0].live); ok {
				evidence = append(evidence, Evidence{"last write to " + stuck[0].name,
					fmt.Sprintf("%s, %s ago", manager, roundDuration(now.Sub(when)))})
				if pod, ok := d.podOf(manager); ok {
					evidence = append(evidence, Evidence{"writer's pod", pod.Describe()})
				}
			}
			evidence = append(evidence, Evidence{"objects matching Git", fmt.Sprintf("%d of %d", matching, len(desired))})
			findings = append(findings, Finding{
				Detector: d.Name(),
				Reason:   ReasonGitNotApplied,
				Subject:  subject,
				Summary: fmt.Sprintf("%s: %s moved to %s %s ago and the cluster has not followed.",
					strings.Join(names, ", "), rule.Branch, shortHash(rev.Hash), roundDuration(stuck[0].wait)),
				Evidence: evidence,
			})
		}

		level := LevelOK
		value := fmt.Sprintf("%s, %d of %d applied", shortHash(rev.Hash), matching, len(desired))
		if matching < len(desired) {
			value += fmt.Sprintf(", waiting %s", roundDuration(longest))
		}
		if len(stuck) > 0 {
			level = LevelBad
		}
		signals = append(signals, Signal{Subject: subject, Value: value, Level: level})
	}

	for key := range d.differing {
		if !present[key] {
			delete(d.differing, key)
		}
	}
	d.signals = signals
	return findings, nil
}

// podOf resolves a field manager name to a pod when exactly one running pod
// is named after it, which is how a Deployment's pods are named.
func (d *GitOpsDetector) podOf(manager string) (PodStatus, bool) {
	if d.Pods == nil {
		return PodStatus{}, false
	}
	var match []PodStatus
	for _, pod := range d.Pods.List() {
		if strings.HasPrefix(pod.Name, manager+"-") && !pod.Terminating {
			match = append(match, pod)
		}
	}
	if len(match) != 1 {
		return PodStatus{}, false
	}
	return match[0], true
}

// parseManifests decodes the files of a revision, in path order.
func parseManifests(files map[string][]byte, kind string) ([]*unstructured.Unstructured, error) {
	names := make([]string, 0, len(files))
	for name := range files {
		if ext := path.Ext(name); ext == ".yaml" || ext == ".yml" {
			names = append(names, name)
		}
	}
	sort.Strings(names)

	objects := make([]*unstructured.Unstructured, 0, len(names))
	for _, name := range names {
		var content map[string]any
		if err := yaml.Unmarshal(files[name], &content); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		obj := &unstructured.Unstructured{Object: content}
		if obj.GetKind() != kind {
			return nil, fmt.Errorf("%s is a %q; this rule compares %s only", name, obj.GetKind(), kind)
		}
		if obj.GetName() == "" {
			return nil, fmt.Errorf("%s: metadata.name is required", name)
		}
		objects = append(objects, obj)
	}
	return objects, nil
}

// diffAgainstLive lists the fields the manifest sets that the live object
// does not match. A nil live object is one difference.
func diffAgainstLive(want, live *unstructured.Unstructured) []string {
	if live == nil {
		return []string{"does not exist in the cluster"}
	}
	// Round-trip through JSON so numbers compare by value, whichever client
	// decoded them.
	var have map[string]any
	raw, err := json.Marshal(live.Object)
	if err == nil {
		err = json.Unmarshal(raw, &have)
	}
	if err != nil {
		return []string{"live object could not be read: " + err.Error()}
	}

	var diffs []string
	keys := make([]string, 0, len(want.Object))
	for key := range want.Object {
		switch key {
		case "apiVersion", "kind", "metadata", "status":
		default:
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	for _, key := range keys {
		diffFields(key, want.Object[key], have[key], &diffs)
	}
	return diffs
}

func diffFields(fieldPath string, want, have any, diffs *[]string) {
	if wantMap, ok := want.(map[string]any); ok {
		haveMap, _ := have.(map[string]any)
		keys := make([]string, 0, len(wantMap))
		for key := range wantMap {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			diffFields(fieldPath+"."+key, wantMap[key], haveMap[key], diffs)
		}
		return
	}
	if reflect.DeepEqual(want, have) {
		return
	}
	if have == nil {
		*diffs = append(*diffs, fmt.Sprintf("%s is unset, Git says %s", fieldPath, renderValue(want)))
		return
	}
	*diffs = append(*diffs, fmt.Sprintf("%s is %s, Git says %s", fieldPath, renderValue(have), renderValue(want)))
}

func renderValue(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	if s := string(raw); len(s) <= 40 {
		return s
	}
	return string(raw[:37]) + "..."
}

func summarizeDiffs(diffs []string) string {
	const shown = 2
	if len(diffs) <= shown {
		return strings.Join(diffs, "; ")
	}
	return fmt.Sprintf("%s; and %d more", strings.Join(diffs[:shown], "; "), len(diffs)-shown)
}

// lastWrite reads who last wrote the live object and when, from the
// managedFields the apiserver keeps. The time is the apiserver's.
func lastWrite(live *unstructured.Unstructured) (manager string, when time.Time, ok bool) {
	if live == nil {
		return "", time.Time{}, false
	}
	for _, entry := range live.GetManagedFields() {
		if entry.Time == nil || entry.Manager == "" {
			continue
		}
		if !ok || entry.Time.Time.After(when) {
			manager, when, ok = entry.Manager, entry.Time.Time, true
		}
	}
	return manager, when, ok
}

func shortHash(hash string) string {
	if len(hash) > 7 {
		return hash[:7]
	}
	return hash
}
