// watcher infers stuck work from state that workers have to leave behind:
// Leases and object status in the apiserver, consumer group state in the
// queue, and the gap between a Git branch and the objects it describes.
//
// It runs in its own namespace under its own ServiceAccount. It reads the
// apiserver, the queue and Git and nothing else; it never connects to a worker,
// and no worker is given a client for it or a copy of its rules.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/redis/go-redis/v9"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/hariharanragothaman/amd-devops-world-2026/watcher/internal/config"
	"github.com/hariharanragothaman/amd-devops-world-2026/watcher/internal/detect"
	"github.com/hariharanragothaman/amd-devops-world-2026/watcher/internal/engine"
	"github.com/hariharanragothaman/amd-devops-world-2026/watcher/internal/findings"
	"github.com/hariharanragothaman/amd-devops-world-2026/watcher/internal/ui"
)

func main() {
	rulesPath := flag.String("rules", "/etc/oblivious/rules.yaml", "path to the rules file")
	listen := flag.String("listen", ":8080", "address for the dashboard, API and metrics")
	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	rules, err := config.Load(*rulesPath)
	if err != nil {
		fatal(log, "load rules", err)
	}

	kubeConfig, err := kubeConfig()
	if err != nil {
		fatal(log, "kube config", err)
	}
	kube, err := kubernetes.NewForConfig(kubeConfig)
	if err != nil {
		fatal(log, "kube client", err)
	}

	pods := detect.NewPodIndex(kube, rules.Namespaces)
	detectors := []detect.Detector{
		&detect.LeaseDetector{
			Leases:              detect.KubeLeases{Client: kube},
			Pods:                pods,
			Namespaces:          rules.Namespaces,
			StaleAfterDurations: rules.Lease.StaleAfterDurations,
			HolderGoneAfter:     rules.Lease.HolderGoneAfter.Std(),
		},
	}

	if len(rules.Queue.Streams) > 0 {
		rdb := redis.NewClient(&redis.Options{
			Addr:         envOr("REDIS_ADDR", "redis.queue.svc:6379"),
			Username:     os.Getenv("REDIS_USERNAME"),
			Password:     os.Getenv("REDIS_PASSWORD"),
			DialTimeout:  2 * time.Second,
			ReadTimeout:  2 * time.Second,
			WriteTimeout: 2 * time.Second,
		})
		defer rdb.Close()
		queue := &detect.QueueDetector{Streams: detect.RedisStreams{Client: rdb}, Pods: pods}
		for _, s := range rules.Queue.Streams {
			queue.Rules = append(queue.Rules, detect.QueueRule{
				Stream:           s.Stream,
				PendingIdleAfter: s.PendingIdleAfter.Std(),
				LagWindow:        s.LagWindow.Std(),
				MinLag:           s.MinLag,
			})
		}
		detectors = append(detectors, queue)
	}

	dyn, err := dynamic.NewForConfig(kubeConfig)
	if err != nil {
		fatal(log, "dynamic client", err)
	}

	if len(rules.Progress.Resources) > 0 {
		progress := &detect.ProgressDetector{Objects: detect.KubeObjects{Client: dyn}, Namespaces: rules.Namespaces}
		for _, r := range rules.Progress.Resources {
			progress.Rules = append(progress.Rules, detect.ProgressRule{
				Group: r.Group, Version: r.Version, Resource: r.Resource, StuckAfter: r.StuckAfter.Std(),
			})
		}
		detectors = append(detectors, progress)
	}

	if len(rules.GitOps.Sources) > 0 {
		gitops := &detect.GitOpsDetector{Git: &detect.GitRemote{}, Live: detect.KubeLive{Client: dyn}, Pods: pods}
		for _, s := range rules.GitOps.Sources {
			gitops.Rules = append(gitops.Rules, detect.GitRule{
				Name: s.Name, URL: s.URL, Branch: s.Branch, Path: s.Path,
				Kind: s.Kind, Group: s.Group, Version: s.Version, Resource: s.Resource, Namespace: s.Namespace,
				NotAppliedAfter: s.NotAppliedAfter.Std(),
			})
		}
		detectors = append(detectors, gitops)
	}

	eng := &engine.Engine{
		Interval:   rules.PollInterval.Std(),
		Namespaces: rules.Namespaces,
		Pods:       pods,
		Detectors:  detectors,
		Store:      findings.NewStore(),
		Log:        log,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	go eng.Run(ctx)

	registry := prometheus.NewRegistry()
	registry.MustRegister(engine.Collector{Engine: eng})

	mux := http.NewServeMux()
	ui.Register(mux, eng.State)
	mux.Handle("GET /metrics", promhttp.HandlerFor(registry, promhttp.HandlerOpts{}))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })

	server := &http.Server{Addr: *listen, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()

	names := make([]string, len(detectors))
	for i, d := range detectors {
		names[i] = d.Name()
	}
	log.Info("watcher started", "listen", *listen, "namespaces", rules.Namespaces,
		"detectors", names, "pollInterval", rules.PollInterval.Std().String())

	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fatal(log, "http server", err)
	}
}

// kubeConfig uses the pod's ServiceAccount in a cluster and KUBECONFIG
// outside one, so the watcher can be run from a laptop during development.
func kubeConfig() (*rest.Config, error) {
	if cfg, err := rest.InClusterConfig(); err == nil {
		return cfg, nil
	}
	return clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		clientcmd.NewDefaultClientConfigLoadingRules(), &clientcmd.ConfigOverrides{}).ClientConfig()
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func fatal(log *slog.Logger, what string, err error) {
	log.Error(what, "error", err)
	os.Exit(1)
}
