// widget-operator is a deliberately ordinary single-replica operator: leader
// election on a Lease, an informer, a work queue, and a reconcile loop that
// copies metadata.generation into status.observedGeneration.
//
// It carries one demo fault. A Widget with spec.fault=hang makes reconcile
// block forever, standing in for a call to a dependency made without a
// deadline. The operator's own watchdog notices and steps down so it can
// restart cleanly, but the shutdown path waits for in-flight reconciles, and
// the stuck one never returns. The process stays up, the probes stay green,
// and the Lease stops being renewed.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/dynamic/dynamicinformer"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/cache"
	"k8s.io/client-go/tools/leaderelection"
	"k8s.io/client-go/tools/leaderelection/resourcelock"
	"k8s.io/client-go/util/workqueue"

	"github.com/hariharanragothaman/amd-devops-world-2026/workers/internal/health"
)

// Lease timings are short so the demo moves quickly. Production operators
// usually run 15s / 10s / 2s.
const (
	leaseName         = "widget-operator"
	leaseDuration     = 6 * time.Second
	renewDeadline     = 4 * time.Second
	retryPeriod       = 1 * time.Second
	reconcileDeadline = 3 * time.Second
)

var widgetGVR = schema.GroupVersionResource{Group: "shop.example.com", Version: "v1", Resource: "widgets"}

type operator struct {
	dyn       dynamic.Interface
	namespace string

	inFlightSince atomic.Int64   // unix nanos when the current reconcile began, 0 if idle
	inFlight      sync.WaitGroup // reconciles that have started and not returned
}

func main() {
	log.SetFlags(log.Ltime | log.Lmicroseconds)

	namespace := envOr("POD_NAMESPACE", "workers")
	identity := envOr("POD_NAME", hostname())

	cfg, err := rest.InClusterConfig()
	if err != nil {
		log.Fatalf("kube config: %v", err)
	}
	op := &operator{dyn: dynamic.NewForConfigOrDie(cfg), namespace: namespace}

	// Ready means the process is up, leader or not, as in most operators
	// (kubebuilder scaffolds readyz as a ping). Tying readiness to leadership
	// would deadlock a rolling update: the new pod could not become Ready
	// until the old one, which is only removed once the new one is Ready,
	// gave up the Lease.
	go health.Serve(":8081", func() bool { return true })

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	leaderCtx, stepDown := context.WithCancel(ctx)
	defer stepDown()

	lock := &resourcelock.LeaseLock{
		LeaseMeta:  metav1.ObjectMeta{Name: leaseName, Namespace: namespace},
		Client:     kubernetes.NewForConfigOrDie(cfg).CoordinationV1(),
		LockConfig: resourcelock.ResourceLockConfig{Identity: identity},
	}

	leaderelection.RunOrDie(leaderCtx, leaderelection.LeaderElectionConfig{
		Lock:          lock,
		LeaseDuration: leaseDuration,
		RenewDeadline: renewDeadline,
		RetryPeriod:   retryPeriod,
		// RELEASE_LEASE=on makes the operator give the Lease up when it
		// steps down, as many operators are configured to. The Lease is
		// then left with no holder rather than a stale one.
		ReleaseOnCancel: os.Getenv("RELEASE_LEASE") == "on",
		Callbacks: leaderelection.LeaderCallbacks{
			OnStartedLeading: func(ctx context.Context) {
				log.Printf("leader: %s acquired lease %s/%s", identity, namespace, leaseName)
				op.run(ctx, stepDown)
			},
			OnStoppedLeading: func() {
				log.Printf("leader: %s stopped leading", identity)
			},
		},
	})

	// The fault: a polite shutdown that waits for work which will never
	// finish. kube-controller-manager avoids this by exiting hard the moment
	// it loses the lease.
	log.Printf("shutdown: waiting for in-flight reconciles to drain before exit")
	op.inFlight.Wait()
	log.Printf("shutdown: drained, exiting")
}

func (o *operator) run(ctx context.Context, stepDown context.CancelFunc) {
	factory := dynamicinformer.NewFilteredDynamicSharedInformerFactory(o.dyn, 30*time.Second, o.namespace, nil)
	informer := factory.ForResource(widgetGVR).Informer()
	queue := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[string]())

	enqueue := func(obj any) {
		if key, err := cache.MetaNamespaceKeyFunc(obj); err == nil {
			queue.Add(key)
		}
	}
	if _, err := informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    enqueue,
		UpdateFunc: func(_, obj any) { enqueue(obj) },
	}); err != nil {
		log.Fatalf("informer: %v", err)
	}

	factory.Start(ctx.Done())
	if !cache.WaitForCacheSync(ctx.Done(), informer.HasSynced) {
		return
	}
	log.Printf("operator: cache synced, reconciling widgets in %q", o.namespace)

	// WATCHDOG=off leaves a stuck reconcile alone, so the operator keeps the
	// Lease and keeps renewing it while doing no work.
	if os.Getenv("WATCHDOG") != "off" {
		go o.watchdog(ctx, stepDown)
	}
	go func() {
		for o.processNext(queue, informer.GetStore()) {
		}
	}()

	<-ctx.Done()
	queue.ShutDown()
}

func (o *operator) processNext(queue workqueue.TypedRateLimitingInterface[string], store cache.Store) bool {
	key, shutdown := queue.Get()
	if shutdown {
		return false
	}
	defer queue.Done(key)

	o.inFlight.Add(1)
	o.inFlightSince.Store(time.Now().UnixNano())
	defer func() {
		o.inFlightSince.Store(0)
		o.inFlight.Done()
	}()

	if err := o.reconcile(key, store); err != nil {
		log.Printf("reconcile %s: %v", key, err)
		queue.AddRateLimited(key)
		return true
	}
	queue.Forget(key)
	return true
}

func (o *operator) reconcile(key string, store cache.Store) error {
	obj, exists, err := store.GetByKey(key)
	if err != nil || !exists {
		return err
	}
	widget := obj.(*unstructured.Unstructured)

	generation := widget.GetGeneration()
	observed, _, _ := unstructured.NestedInt64(widget.Object, "status", "observedGeneration")
	if observed == generation {
		return nil
	}

	fetchBlueprint(widget)

	patch, err := json.Marshal(map[string]any{
		"status": map[string]any{"observedGeneration": generation, "phase": "Ready"},
	})
	if err != nil {
		return err
	}
	_, err = o.dyn.Resource(widgetGVR).Namespace(widget.GetNamespace()).Patch(
		context.Background(), widget.GetName(), types.MergePatchType, patch, metav1.PatchOptions{}, "status")
	if err != nil {
		return fmt.Errorf("patch status: %w", err)
	}
	log.Printf("reconcile %s: generation %d observed", key, generation)
	return nil
}

// fetchBlueprint stands in for a call to an external dependency. With
// spec.fault=hang it behaves like that call made with no deadline against a
// peer that accepted the connection and then went quiet.
func fetchBlueprint(widget *unstructured.Unstructured) {
	if fault, _, _ := unstructured.NestedString(widget.Object, "spec", "fault"); fault == "hang" {
		log.Printf("reconcile %s/%s: fetching blueprint (no deadline set)", widget.GetNamespace(), widget.GetName())
		select {}
	}
	time.Sleep(50 * time.Millisecond)
}

// watchdog is the operator monitoring itself from inside its own layer. It
// does detect the stuck reconcile. Its remedy, a graceful step-down, is what
// leaves the process alive, Ready, and holding a Lease nobody renews.
func (o *operator) watchdog(ctx context.Context, stepDown context.CancelFunc) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			since := o.inFlightSince.Load()
			if since == 0 {
				continue
			}
			if stuck := time.Since(time.Unix(0, since)); stuck > reconcileDeadline {
				log.Printf("watchdog: reconcile in flight for %s, stepping down for a clean restart", stuck.Round(time.Second))
				stepDown()
				return
			}
		}
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func hostname() string {
	h, _ := os.Hostname()
	return h
}
