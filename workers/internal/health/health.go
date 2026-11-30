// Package health serves the probe endpoints the kubelet calls.
//
// This is the worker's own layer reporting on itself. /healthz proves only
// that the HTTP goroutine is being scheduled; it says nothing about whether
// the goroutine doing the real work is making progress.
package health

import (
	"log"
	"net/http"
)

// Serve blocks, answering /healthz with 200 and /readyz with 200 once ready
// reports true.
func Serve(addr string, ready func() bool) {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		if !ready() {
			http.Error(w, "not ready", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("ok\n"))
	})
	log.Printf("health: listening on %s", addr)
	if err := http.ListenAndServe(addr, mux); err != nil {
		log.Fatalf("health: %v", err)
	}
}
