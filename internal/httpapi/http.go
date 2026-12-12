// Package httpapi exposes the latest observation without running a new scan.
package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/canta-9142/nix-exporter/internal/monitor"
)

func New(snapshot func() monitor.Snapshot) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, _ *http.Request) {
		s := snapshot()
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		success := 0
		if s.Status == "ok" {
			success = 1
			fmt.Fprintf(w, "# HELP nix_exporter_active_builds Active builds observed on this host.\n"+
				"# TYPE nix_exporter_active_builds gauge\nnix_exporter_active_builds %d\n", len(s.Builds))
		}
		fmt.Fprintf(w, "# HELP nix_exporter_collection_success Whether the latest observation is complete and fresh.\n"+
			"# TYPE nix_exporter_collection_success gauge\nnix_exporter_collection_success %d\n", success)
		var lastSuccess int64
		if !s.LastSuccessAt.IsZero() {
			lastSuccess = s.LastSuccessAt.Unix()
		}
		fmt.Fprintf(w, "# HELP nix_exporter_last_success_timestamp_seconds Unix timestamp of the last complete observation.\n"+
			"# TYPE nix_exporter_last_success_timestamp_seconds gauge\nnix_exporter_last_success_timestamp_seconds %d\n", lastSuccess)
	})
	mux.HandleFunc("GET /api/v1/builds", func(w http.ResponseWriter, _ *http.Request) {
		s := snapshot()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if s.Status != "ok" {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		_ = json.NewEncoder(w).Encode(s)
	})
	return mux
}
