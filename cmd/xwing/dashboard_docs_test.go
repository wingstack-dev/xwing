package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDashboardServesEmbeddedDocumentation(t *testing.T) {
	handler, err := newDashboardHandler()
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ path, heading string }{
		{"/docs", "<h1>xwing docs</h1>"},
		{"/docs?p=dashboard", "<h1>Dashboard</h1>"},
	} {
		t.Run(test.path, func(t *testing.T) {
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7777"+test.path, nil))
			if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), test.heading) {
				t.Fatalf("docs response status %d does not contain %q: %s", response.Code, test.heading, response.Body.String())
			}
		})
	}
}
