// Package ui serves the dashboard and the JSON API.
package ui

import (
	_ "embed"
	"encoding/json"
	"net/http"

	"github.com/hariharanragothaman/amd-devops-world-2026/watcher/internal/engine"
)

//go:embed index.html
var indexHTML []byte

// Register adds the dashboard and API routes to mux.
func Register(mux *http.ServeMux, state func() engine.State) {
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(indexHTML)
	})
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, state())
	})
	mux.HandleFunc("GET /api/findings", func(w http.ResponseWriter, _ *http.Request) {
		s := state()
		writeJSON(w, map[string]any{"active": s.Active, "resolved": s.Resolved})
	})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}
