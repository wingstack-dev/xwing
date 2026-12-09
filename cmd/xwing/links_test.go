package main

import (
	"testing"

	"github.com/wingstack-dev/xwing/internal/config"
	"github.com/wingstack-dev/xwing/internal/env"
)

func TestResolveWorkspaceLinksPreservesURLsAndExpandsReferences(t *testing.T) {
	s := env.Session{
		Ticket: "ENG-17",
		Tickets: []env.Annotation{
			{Value: "ENG-17"},
			{Value: "https://linear.app/acme/issue/OPS-9"},
		},
		PullRequests: []env.Annotation{
			{Value: "acme/api#42"},
			{Value: "https://github.com/acme/web/pull/7"},
		},
	}
	cfg := config.Config{Trackers: map[string]config.Tracker{"ENG": {Kind: "linear", Link: "https://linear.app/acme/issue/{key}"}}, Links: config.Links{DefaultHost: "https://github.com"}}
	links := resolveWorkspaceLinks(s, cfg)
	if len(links) != 4 {
		t.Fatalf("links = %+v", links)
	}
	want := map[string]string{
		"ENG-17":                              "https://linear.app/acme/issue/ENG-17",
		"https://linear.app/acme/issue/OPS-9": "https://linear.app/acme/issue/OPS-9",
		"acme/api#42":                         "https://github.com/acme/api/pull/42",
		"https://github.com/acme/web/pull/7":  "https://github.com/acme/web/pull/7",
	}
	for _, link := range links {
		if link.URL != want[link.Reference] || !link.Resolved {
			t.Fatalf("link = %+v", link)
		}
	}
}

func TestResolveWorkspaceLinksKeepsUnknownReferencesVisible(t *testing.T) {
	s := env.Session{Tickets: []env.Annotation{{Value: "UNKNOWN-1"}}, PullRequests: []env.Annotation{{Value: "#9"}}}
	links := resolveWorkspaceLinks(s, config.Config{})
	if len(links) != 2 || links[0].Resolved || links[1].Resolved {
		t.Fatalf("links = %+v", links)
	}
}
