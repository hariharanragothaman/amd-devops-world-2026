package detect

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// PodStatus is what the worker's own layer says about a pod: phase, probe
// results and restarts, as the kubelet reported them to the apiserver.
type PodStatus struct {
	Namespace       string    `json:"namespace"`
	Name            string    `json:"name"`
	Phase           string    `json:"phase"`
	Ready           bool      `json:"ready"`
	ReadyContainers int       `json:"readyContainers"`
	Containers      int       `json:"containers"`
	Restarts        int32     `json:"restarts"`
	Terminating     bool      `json:"terminating"`
	Created         time.Time `json:"created"`
}

// Describe renders the status the way `kubectl get pods` would.
func (p PodStatus) Describe() string {
	phase := p.Phase
	if p.Terminating {
		phase = "Terminating"
	}
	ready := "not Ready"
	if p.Ready {
		ready = "Ready"
	}
	restarts := "restarts"
	if p.Restarts == 1 {
		restarts = "restart"
	}
	return fmt.Sprintf("%s, %s %d/%d, %d %s", phase, ready, p.ReadyContainers, p.Containers, p.Restarts, restarts)
}

// PodIndex is a per-poll snapshot of pod status in the watched namespaces,
// read from the apiserver. The watcher never calls a pod directly.
type PodIndex struct {
	client     kubernetes.Interface
	namespaces []string

	mu   sync.RWMutex
	pods map[string]PodStatus
}

func NewPodIndex(client kubernetes.Interface, namespaces []string) *PodIndex {
	return &PodIndex{client: client, namespaces: namespaces, pods: map[string]PodStatus{}}
}

func (p *PodIndex) Refresh(ctx context.Context) error {
	next := map[string]PodStatus{}
	for _, ns := range p.namespaces {
		list, err := p.client.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{})
		if err != nil {
			return fmt.Errorf("list pods in %s: %w", ns, err)
		}
		for i := range list.Items {
			st := podStatus(&list.Items[i])
			next[st.Namespace+"/"+st.Name] = st
		}
	}
	p.mu.Lock()
	p.pods = next
	p.mu.Unlock()
	return nil
}

func (p *PodIndex) Pod(namespace, name string) (PodStatus, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	st, ok := p.pods[namespace+"/"+name]
	return st, ok
}

func (p *PodIndex) PodNamed(name string) (PodStatus, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	for _, ns := range p.namespaces {
		if st, ok := p.pods[ns+"/"+name]; ok {
			return st, true
		}
	}
	return PodStatus{}, false
}

func (p *PodIndex) List() []PodStatus {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]PodStatus, 0, len(p.pods))
	for _, st := range p.pods {
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Namespace != out[j].Namespace {
			return out[i].Namespace < out[j].Namespace
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func podStatus(pod *corev1.Pod) PodStatus {
	st := PodStatus{
		Namespace:   pod.Namespace,
		Name:        pod.Name,
		Phase:       string(pod.Status.Phase),
		Containers:  len(pod.Spec.Containers),
		Terminating: pod.DeletionTimestamp != nil,
		Created:     pod.CreationTimestamp.Time,
	}
	for _, cs := range pod.Status.ContainerStatuses {
		if cs.Ready {
			st.ReadyContainers++
		}
		st.Restarts += cs.RestartCount
	}
	for _, cond := range pod.Status.Conditions {
		if cond.Type == corev1.PodReady {
			st.Ready = cond.Status == corev1.ConditionTrue
		}
	}
	return st
}
