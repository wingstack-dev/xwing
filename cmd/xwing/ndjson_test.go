package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"testing"

	"github.com/wingstack-dev/xwing/internal/docs"
)

// decodeNDJSON fails on the first line that is not a complete JSON value.
func decodeNDJSON[T any](t *testing.T, out []byte) []T {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(out))
	var got []T
	for {
		var v T
		err := dec.Decode(&v)
		if errors.Is(err, io.EOF) {
			return got
		}
		if err != nil {
			t.Fatalf("decode NDJSON record %d: %v\noutput:\n%s", len(got), err, out)
		}
		got = append(got, v)
	}
}

// Bodies made the listing 28890 bytes on one line.
func TestDocsListingIsAnIndexAndReadsStayWhole(t *testing.T) {
	bin := buildXwing(t)
	out, stderr, code := runXwing(t, bin, "docs", "-o", "json")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	entries := decodeNDJSON[map[string]any](t, []byte(out))
	if len(entries) != len(docs.Pages()) {
		t.Fatalf("listing emitted %d records for %d pages", len(entries), len(docs.Pages()))
	}
	for _, e := range entries {
		if _, carried := e["body"]; carried {
			t.Errorf("the listing carries a body: %v", e["slug"])
		}
		for _, want := range []string{"slug", "title", "blurb"} {
			if _, ok := e[want]; !ok {
				t.Errorf("listing entry missing %q: %v", want, e)
			}
		}
	}

	// safety: dropping the body is only sound because the read path still has it.
	page, stderr, code := runXwing(t, bin, "docs", docs.Pages()[0].Slug, "-o", "json")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	var full map[string]any
	if err := json.Unmarshal([]byte(page), &full); err != nil {
		t.Fatal(err)
	}
	if body, _ := full["body"].(string); body == "" {
		t.Error("reading one page must still carry its body")
	}
}
