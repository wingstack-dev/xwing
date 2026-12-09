package main

import (
	"encoding/json"
	"math"
	"net"
	"net/http"
	"sort"
	"sync"
	"time"
)

const dashboardMetricWindow = 128

var dashboardMetricRoutes = []string{"/", "/docs", "/delete-preview", "/gc-preview", "/actions", "/jobs/{id}", "/_xwing/health", "/metrics"}

type dashboardMetricSample struct {
	milliseconds float64
	bytes        int
}
type dashboardRouteMetric struct {
	Route         string  `json:"route"`
	Count         uint64  `json:"count"`
	Window        int     `json:"window"`
	ColdMS        float64 `json:"cold_ms"`
	P95MS         float64 `json:"server_p95_ms"`
	ResponseBytes int     `json:"response_bytes"`
}
type dashboardMeasurements struct {
	next    http.Handler
	mu      sync.Mutex
	samples map[string][]dashboardMetricSample
	counts  map[string]uint64
	cold    map[string]float64
}

func instrumentDashboard(next http.Handler) http.Handler {
	return &dashboardMeasurements{next: next, samples: map[string][]dashboardMetricSample{}, counts: map[string]uint64{}, cold: map[string]float64{}}
}

func dashboardMetricRoute(r *http.Request) string {
	switch r.URL.Path {
	case "/", "/docs", "/delete-preview", "/gc-preview", "/actions", "/_xwing/health", "/metrics":
		return r.URL.Path
	}
	if len(r.URL.Path) > 6 && r.URL.Path[:6] == "/jobs/" {
		return "/jobs/{id}"
	}
	return ""
}

func (m *dashboardMeasurements) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	route := dashboardMetricRoute(r)
	if route == "" {
		m.next.ServeHTTP(w, r)
		return
	}
	started := time.Now()
	response := &dashboardMeasuredResponse{ResponseWriter: w}
	defer func() {
		m.record(route, dashboardMetricSample{float64(time.Since(started)) / float64(time.Millisecond), response.bytes})
	}()
	if route == "/metrics" {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			http.Error(response, "Use the dashboard's loopback address.", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet {
			response.Header().Set("Allow", "GET")
			http.Error(response, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		response.Header().Set("Content-Type", "application/json")
		response.Header().Set("Cache-Control", "no-store")
		response.Header().Set("X-Content-Type-Options", "nosniff")
		response.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		_ = json.NewEncoder(response).Encode(m.snapshot())
		return
	}
	m.next.ServeHTTP(response, r)
}

func (m *dashboardMeasurements) record(route string, sample dashboardMetricSample) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := m.counts[route]
	if n == 0 {
		m.cold[route] = sample.milliseconds
	}
	samples := m.samples[route]
	if len(samples) < dashboardMetricWindow {
		samples = append(samples, sample)
	} else {
		samples[n%dashboardMetricWindow] = sample
	}
	m.samples[route] = samples
	m.counts[route] = n + 1
}

func (m *dashboardMeasurements) snapshot() []dashboardRouteMetric {
	m.mu.Lock()
	defer m.mu.Unlock()
	result := make([]dashboardRouteMetric, 0, len(dashboardMetricRoutes))
	for _, route := range dashboardMetricRoutes {
		samples := m.samples[route]
		if len(samples) == 0 {
			continue
		}
		times := make([]float64, len(samples))
		size := 0
		for i, s := range samples {
			times[i] = s.milliseconds
			size = max(size, s.bytes)
		}
		sort.Float64s(times)
		result = append(result, dashboardRouteMetric{route, m.counts[route], len(samples), m.cold[route], times[int(math.Ceil(.95*float64(len(times))))-1], size})
	}
	return result
}

type dashboardMeasuredResponse struct {
	http.ResponseWriter
	bytes int
}

func (w *dashboardMeasuredResponse) Write(p []byte) (int, error) {
	n, e := w.ResponseWriter.Write(p)
	w.bytes += n
	return n, e
}
func (w *dashboardMeasuredResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }
