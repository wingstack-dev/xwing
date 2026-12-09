package main

import (
	"strings"
	"testing"
)

func TestDocsRefusesWebCombinedWithAnArgumentItCannotHonor(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"slug after --web", []string{"--web", "overview"}, `drop the slug "overview"`},
		{"slug before --web", []string{"overview", "--web"}, `drop the slug "overview"`},
		{"unknown slug still names the conflict", []string{"--web", "nope"}, `drop the slug "nope"`},
		{"explicit -o", []string{"--web", "-o", "json"}, "-o json applies only without --web"},
		{"explicit -o in the joined form", []string{"--web", "-o=plain"}, "-o plain applies only without --web"},
		// safety: the error has to quote the word the caller typed, not the one the parser bound.
		{"an alias is quoted as written", []string{"--web", "-o", "human"}, "-o human applies only without --web"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := parseDocsArgs(tc.args)
			if err == nil {
				t.Fatalf("docs %s parsed to %+v, so an argument it cannot honor was dropped",
					strings.Join(tc.args, " "), req)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not name the conflict %q", err, tc.want)
			}
			if !strings.Contains(err.Error(), "--web") {
				t.Errorf("error %q does not name --web as the other half of the conflict", err)
			}
		})
	}
}

func TestDocsParsesTheShapesItCanHonor(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want docsRequest
	}{
		{"the index", nil, docsRequest{}},
		{"one page", []string{"overview"}, docsRequest{slug: "overview", slugWritten: true}},
		{"one page as json", []string{"overview", "-o", "json"}, docsRequest{slug: "overview", slugWritten: true, out: "json"}},
		// safety: a piped `docs --web | tee` writes no -o, so nothing contradicts --web.
		{"serve every page", []string{"--web"}, docsRequest{web: true}},
		// safety: `docs "$SLUG"` with SLUG unset asks for a page, not for the listing.
		{"an empty slug is still a slug", []string{""}, docsRequest{slugWritten: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseDocsArgs(tc.args)
			if err != nil {
				t.Fatalf("docs %s was refused: %v", strings.Join(tc.args, " "), err)
			}
			if got != tc.want {
				t.Errorf("docs %s parsed to %+v, want %+v", strings.Join(tc.args, " "), got, tc.want)
			}
		})
	}
}

func TestBinaryStillAcceptsTheShapesWithoutWeb(t *testing.T) {
	bin := buildXwing(t)
	cases := []struct {
		name string
		args []string
	}{
		{"the index", []string{"docs"}},
		{"one page", []string{"docs", "overview"}},
		{"one page as json", []string{"docs", "overview", "-o", "json"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stdout, stderr, code := runXwing(t, bin, tc.args...)
			if code != 0 {
				t.Fatalf("exit %d, stderr %q", code, stderr)
			}
			if stdout == "" {
				t.Error("printed nothing")
			}
		})
	}
}

func TestBinaryRefusesWebCombinedWithASlugOrAnExplicitFormat(t *testing.T) {
	bin := buildXwing(t)
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"slug and --web", []string{"docs", "overview", "--web"}, `drop the slug "overview"`},
		{"--web and -o", []string{"docs", "--web", "-o", "json"}, "applies only without --web"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stdout, stderr, code := runXwing(t, bin, tc.args...)
			if code != 1 {
				t.Fatalf("exit %d, want 1 (stdout %q, stderr %q)", code, stdout, stderr)
			}
			// safety: a reader who got a page back would never learn the argument went unread.
			if stdout != "" {
				t.Errorf("wrote to stdout: %q", stdout)
			}
			if !strings.Contains(stderr, tc.want) {
				t.Errorf("stderr %q does not name the conflict %q", stderr, tc.want)
			}
		})
	}
}

func TestBinaryRejectsAnExplicitlyEmptySlug(t *testing.T) {
	bin := buildXwing(t)
	stdout, stderr, code := runXwing(t, bin, "docs", "")
	if code != 1 {
		t.Fatalf("exit %d, want 1 (stdout %q, stderr %q)", code, stdout, stderr)
	}
	if stdout != "" {
		t.Errorf("wrote to stdout: %q", stdout)
	}
	if !strings.Contains(stderr, `no doc page ""`) {
		t.Errorf("stderr %q does not name the missing page", stderr)
	}
}
