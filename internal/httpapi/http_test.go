package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/canta-9142/nix-exporter/internal/monitor"
)

func TestSnapshotExposition(t *testing.T) {
	for _, testcase := range []struct {
		status string
		builds []monitor.Build
		count  string
		code   int
	}{
		{"ok", []monitor.Build{}, "nix_exporter_active_builds 0\n", http.StatusOK},
		{"ok", []monitor.Build{{ID: "private-id", Name: "demo"}}, "nix_exporter_active_builds 1\n", http.StatusOK},
		{"unavailable", []monitor.Build{{ID: "partial"}}, "", http.StatusServiceUnavailable},
		{"starting", []monitor.Build{}, "", http.StatusServiceUnavailable},
		{"stale", []monitor.Build{}, "", http.StatusServiceUnavailable},
	} {
		t.Run(testcase.status+testcase.count, func(t *testing.T) {
			handler := New(func() monitor.Snapshot {
				return monitor.Snapshot{Status: testcase.status, Builds: testcase.builds}
			})
			metrics := httptest.NewRecorder()
			handler.ServeHTTP(metrics, httptest.NewRequest("GET", "/metrics", nil))
			body := metrics.Body.String()
			if metrics.Code != http.StatusOK || strings.Contains(body, "private-id") {
				t.Fatalf("unexpected response: %d %s", metrics.Code, body)
			}
			if testcase.count == "" {
				if strings.Contains(body, "nix_exporter_active_builds") || !strings.Contains(body, "nix_exporter_collection_success 0\n") {
					t.Fatalf("unavailable observation was counted: %s", body)
				}
			} else if !strings.Contains(body, testcase.count) || !strings.Contains(body, "nix_exporter_collection_success 1\n") {
				t.Fatalf("successful observation missing: %s", body)
			}

			api := httptest.NewRecorder()
			handler.ServeHTTP(api, httptest.NewRequest("GET", "/api/v1/builds", nil))
			var result monitor.Snapshot
			if err := json.Unmarshal(api.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if api.Code != testcase.code || result.Status != testcase.status || len(result.Builds) != len(testcase.builds) || result.Builds == nil {
				t.Fatalf("unexpected JSON response: %d %s", api.Code, api.Body.String())
			}
		})
	}
}
