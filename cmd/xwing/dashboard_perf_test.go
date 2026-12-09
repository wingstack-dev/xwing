package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
)

type dashboardPerfBoot struct {
	LoadPerCore float64                `json:"load_per_core"`
	Routes      []dashboardRouteMetric `json:"routes"`
}

func dashboardPerfFixture(t *testing.T) http.Handler {
	t.Helper()
	t.Setenv("XWING_HOME", t.TempDir())
	h, err := newDashboardHandler()
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/", h)
	mux.HandleFunc("GET /_xwing/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintln(w, `{"pid":1}`)
	})
	return instrumentDashboard(mux)
}

func TestDashboardPerfSample(t *testing.T) {
	if os.Getenv("XWING_PERF_SAMPLE") != "1" {
		t.Skip("subprocess fixture sampler")
	}
	h := dashboardPerfFixture(t)
	routes := []string{"/", "/docs", "/_xwing/health", "/metrics"}
	rotation, _ := strconv.Atoi(os.Getenv("XWING_PERF_ROTATION"))
	for n := 0; n < len(routes); n++ {
		route := routes[(n+rotation)%len(routes)]
		for i := 0; i < 25; i++ {
			r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1"+route, nil)
			r.Header.Set("Accept-Encoding", "identity")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != 200 {
				t.Fatalf("%s: %d %s", route, w.Code, w.Body.String())
			}
		}
	}
	load := -1.0
	if b, e := os.ReadFile("/proc/loadavg"); e == nil {
		load, _ = strconv.ParseFloat(strings.Fields(string(b))[0], 64)
		load /= float64(runtime.NumCPU())
	}
	b, _ := json.Marshal(dashboardPerfBoot{load, h.(*dashboardMeasurements).snapshot()})
	fmt.Println("PERF_SAMPLE " + string(b))
}

func sampleDashboardPerf(t *testing.T) []dashboardPerfBoot {
	t.Helper()
	var boots []dashboardPerfBoot
	for i := 0; i < 3; i++ {
		cmd := exec.Command(os.Args[0], "-test.run=^TestDashboardPerfSample$", "-test.v")
		cmd.Env = append(os.Environ(), "XWING_PERF_SAMPLE=1", fmt.Sprintf("XWING_PERF_ROTATION=%d", i))
		b, e := cmd.CombinedOutput()
		if e != nil {
			t.Fatalf("fixture sampling: %v\n%s", e, b)
		}
		found := false
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "PERF_SAMPLE ") {
				var boot dashboardPerfBoot
				if e := json.Unmarshal([]byte(strings.TrimPrefix(line, "PERF_SAMPLE ")), &boot); e != nil {
					t.Fatal(e)
				}
				boots = append(boots, boot)
				found = true
			}
		}
		if !found {
			t.Fatalf("sampler missing results: %s", b)
		}
	}
	return boots
}

type dashboardPerfManifest struct {
	Version    int                `json:"version"`
	Ceilings   map[string]float64 `json:"ceilings"`
	Corpora    map[string]string  `json:"corpora"`
	Tolerances struct {
		TimingPct     float64 `json:"timing_pct"`
		TimingFloorMS float64 `json:"timing_floor_ms"`
		BytesPct      float64 `json:"bytes_pct"`
	} `json:"tolerances"`
	Routes []struct {
		Path      string                        `json:"path"`
		Kind      string                        `json:"kind"`
		Exempt    string                        `json:"exempt"`
		Baselines map[string]map[string]float64 `json:"baselines"`
	} `json:"routes"`
}

func TestDashboardFixturePerformanceBudget(t *testing.T) {
	b, e := os.ReadFile(filepath.Join("..", "..", "perf", "budgets.json"))
	if e != nil {
		t.Fatal(e)
	}
	var manifest dashboardPerfManifest
	if e = json.Unmarshal(b, &manifest); e != nil {
		t.Fatal(e)
	}
	if manifest.Version != 1 {
		t.Fatalf("unsupported performance schema %d", manifest.Version)
	}
	allowed := map[string]bool{"cold_ms": true, "server_p95_ms": true, "response_bytes": true, "lcp_ms": true, "inp_ms": true, "tbt_ms": true, "page_bytes": true, "frame_p95_ms": true}
	for metric := range manifest.Ceilings {
		if !allowed[metric] {
			t.Fatalf("unknown metric %s", metric)
		}
	}
	seen := map[string]bool{}
	for _, route := range manifest.Routes {
		seen[route.Path] = true
		for corpus, baseline := range route.Baselines {
			if _, ok := manifest.Corpora[corpus]; !ok {
				t.Fatalf("undeclared corpus %s", corpus)
			}
			for metric := range baseline {
				if !allowed[metric] {
					t.Fatalf("unknown metric %s", metric)
				}
			}
		}
		if len(route.Baselines) == 0 && route.Exempt == "" {
			t.Fatalf("route %s has no baseline or reason", route.Path)
		}
	}
	for _, route := range dashboardMetricRoutes {
		if !seen[route] {
			t.Fatalf("route %s needs a performance budget entry", route)
		}
	}
	boots := sampleDashboardPerf(t)
	raw, _ := json.Marshal(boots)
	t.Logf("fixture raw boot samples: %s", raw)
	noisy := 0
	for _, boot := range boots {
		if boot.LoadPerCore < 0 || boot.LoadPerCore > 0.8 {
			noisy++
		}
	}
	if noisy > len(boots)/2 {
		t.Log("WARNING: performance timing inconclusive because most samples have missing or high load; response size remains asserted")
	}
	for _, route := range manifest.Routes {
		if route.Exempt != "" {
			t.Logf("%s exempt: %s", route.Path, route.Exempt)
			continue
		}
		baseline := route.Baselines["fixture"]
		for _, metric := range []string{"cold_ms", "server_p95_ms", "response_bytes"} {
			var values []float64
			for _, boot := range boots {
				for _, r := range boot.Routes {
					if r.Route == route.Path {
						switch metric {
						case "cold_ms":
							values = append(values, r.ColdMS)
						case "server_p95_ms":
							values = append(values, r.P95MS)
						case "response_bytes":
							values = append(values, float64(r.ResponseBytes))
						}
					}
				}
			}
			if len(values) != 3 {
				t.Errorf("%s %s not measured", route.Path, metric)
				continue
			}
			sort.Float64s(values)
			value := values[len(values)/2]
			band := math.Max(baseline[metric]*(1+manifest.Tolerances.TimingPct), baseline[metric]+manifest.Tolerances.TimingFloorMS)
			if metric == "response_bytes" {
				band = baseline[metric] * (1 + manifest.Tolerances.BytesPct)
			} else if noisy > len(boots)/2 {
				continue
			}
			t.Logf("%s %s median %.3f raw %v", route.Path, metric, value, values)
			if value > manifest.Ceilings[metric] || value > band {
				t.Errorf("%s %s %.3f exceeds ceiling %.3f or baseline band %.3f", route.Path, metric, value, manifest.Ceilings[metric], band)
			}
		}
	}
	t.Log("Browser LCP, INP, TBT, page bytes, live corpus and whole-daemon startup not measured by this fixture check. Fixture cold measures the first handler request in a fresh test process. No canvas surface.")
}

func TestDashboardMetricsBoundRoutesAndSamples(t *testing.T) {
	h := instrumentDashboard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "abc") })).(*dashboardMeasurements)
	for i := 0; i < 300; i++ {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1/jobs/%d", i), nil))
	}
	rows := h.snapshot()
	if len(rows) != 1 || rows[0].Count != 300 || rows[0].Window != 128 || rows[0].ResponseBytes != 3 {
		t.Fatalf("unexpected bounded metrics: %+v", rows)
	}
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "http://127.0.0.1/unregistered", nil))
	if len(h.snapshot()) != 1 {
		t.Fatal("unknown route grew metrics labels")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://attacker.example/metrics", nil))
	if w.Code != 403 {
		t.Fatalf("metrics host guard: %d", w.Code)
	}
}
