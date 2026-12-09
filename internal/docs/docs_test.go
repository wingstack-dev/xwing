package docs

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func TestPagesLoadInReadingOrder(t *testing.T) {
	pages := Pages()
	if len(pages) == 0 {
		t.Fatal("no pages embedded")
	}
	var got []string
	for _, p := range pages {
		got = append(got, p.Slug)
	}
	for i, want := range order {
		if i >= len(got) || got[i] != want {
			t.Fatalf("reading order %v does not lead the index %v", order, got)
		}
	}
}

func TestFindReportsAMissingSlug(t *testing.T) {
	if _, ok := Find("no-such-page"); ok {
		t.Error("Find claimed a page that does not exist")
	}
	if _, ok := Find(""); ok {
		t.Error("Find claimed a page for the empty slug")
	}
}

func TestTitleAndBlurbReadTheHeadingAndFirstParagraph(t *testing.T) {
	cases := []struct {
		name                 string
		md                   string
		wantTitle, wantBlurb string
	}{
		{
			name:      "heading then paragraph",
			md:        "# Title\n\nFirst line\nsecond line\n\nlater\n",
			wantTitle: "Title",
			wantBlurb: "First line second line",
		},
		{
			name:      "markers stripped from the blurb",
			md:        "# T\n\nRun `xwing env` for **isolation**.\n",
			wantTitle: "T",
			wantBlurb: "Run xwing env for isolation.",
		},
		{name: "no heading", md: "just prose\n"},
		{name: "heading with no body", md: "# Only\n", wantTitle: "Only"},
		{name: "empty", md: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			title, blurb := titleAndBlurb(tc.md)
			if title != tc.wantTitle || blurb != tc.wantBlurb {
				t.Errorf("got (%q, %q), want (%q, %q)", title, blurb, tc.wantTitle, tc.wantBlurb)
			}
		})
	}
}

func TestHTMLRendersTheSupportedSubset(t *testing.T) {
	cases := []struct{ name, md, want string }{
		{"heading", "# H", "<h1>H</h1>"},
		{"subheading", "## H", "<h2>H</h2>"},
		{"paragraph joins soft wraps", "one\ntwo", "<p>one two</p>"},
		{"bullets", "- a\n- b", "<ul>\n<li>a</li>\n<li>b</li>\n</ul>"},
		{"inline code", "a `b` c", "<code>b</code>"},
		{"bold", "a **b** c", "<strong>b</strong>"},
		{"fenced code", "```\nraw\n```", "<pre><code>raw\n</code></pre>"},
		{"link", "[t](https://example.com)", `<a href="https://example.com">t</a>`},
		{"site-local link", "[t](/x)", `<a href="/x">t</a>`},
		{"site-local link with a slug path", "[t](/page)", `<a href="/page">t</a>`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := string(Page{Body: tc.md}.HTML()); !strings.Contains(got, tc.want) {
				t.Errorf("rendering %q gave %q, want it to contain %q", tc.md, got, tc.want)
			}
		})
	}
}

func TestHTMLRendersAWrappedBulletAsOneItem(t *testing.T) {
	const md = "- a bullet that runs\n  onto a second line\n- a second bullet"
	const want = "<ul>\n<li>a bullet that runs onto a second line</li>\n<li>a second bullet</li>\n</ul>\n"
	if got := string(Page{Body: md}.HTML()); got != want {
		t.Errorf("rendering %q gave %q, want %q", md, got, want)
	}
}

// A <p> between <ul> and </ul> is what a wrapped bullet read as a paragraph emits.
func TestShippedPagesPutNoParagraphInsideAList(t *testing.T) {
	for _, p := range Pages() {
		rendered := string(p.HTML())
		for {
			open := strings.Index(rendered, "<ul>")
			if open < 0 {
				break
			}
			end := strings.Index(rendered[open:], "</ul>")
			if end < 0 {
				t.Fatalf("docs page %q left a list open", p.Slug)
			}
			if strings.Contains(rendered[open:open+end], "<p>") {
				t.Errorf("docs page %q renders a <p> inside a <ul>: %q",
					p.Slug, rendered[open:open+end])
			}
			rendered = rendered[open+end:]
		}
	}
}

func TestHTMLNeverEmitsUntrustedMarkup(t *testing.T) {
	cases := []struct{ name, md, unwanted string }{
		{"raw tag in prose", "<script>alert(1)</script>", "<script>"},
		{"tag inside a code fence", "```\n<script>\n```", "<script>"},
		{"javascript href", "[t](javascript:alert(1))", "<a href"},
		{"data href", "[t](data:text/html,x)", "<a href"},
		{"quote in a link text", `[a"b](https://x)`, `"b"`},
		// safety: a protocol-relative href reads as site-local and resolves offsite.
		{"protocol-relative href", "[t](//evil.example)", "<a href"},
		{"protocol-relative href with a third slash", "[t](///evil.example)", "<a href"},
		{"authority written with a backslash", `[t](/\evil.example)`, "<a href"},
		{"authority written with a backslash and a slash", `[t](/\/evil.example)`, "<a href"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := string(Page{Body: tc.md}.HTML()); strings.Contains(got, tc.unwanted) {
				t.Errorf("rendering %q emitted %q, which must be escaped: %q", tc.md, tc.unwanted, got)
			}
		})
	}
}

func TestSafeHrefAdmitsOnlyTargetsThatResolveOnSite(t *testing.T) {
	cases := []struct {
		href string
		want bool
	}{
		{"/page", true},
		{"/", true},
		{"/a/b?p=x#frag", true},
		{"https://example.com", true},
		{"http://example.com/x", true},
		// safety: a backslash is a slash only where a slash would start an authority; one leading
		// backslash is a path on this host.
		{`\evil.example`, true},
		{`/a\b`, true},
		{"//evil.example", false},
		{"///evil.example", false},
		{`/\evil.example`, false},
		{`/\/evil.example`, false},
		{`/\\evil.example`, false},
		{`\\evil.example`, false},
		// safety: browsers trim surrounding spaces and drop embedded tabs before resolving.
		{" //evil.example", false},
		{"/\t/evil.example", false},
		{"javascript:alert(1)", false},
		{"data:text/html,x", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := safeHref(tc.href); got != tc.want {
			t.Errorf("safeHref(%q) = %v, want %v", tc.href, got, tc.want)
		}
	}
}

func TestHTMLClosesAnUnterminatedBlock(t *testing.T) {
	for _, md := range []string{"```\nopen", "- a"} {
		got := string(Page{Body: md}.HTML())
		if strings.Count(got, "<pre>") != strings.Count(got, "</pre>") ||
			strings.Count(got, "<ul>") != strings.Count(got, "</ul>") {
			t.Errorf("rendering %q left a block open: %q", md, got)
		}
	}
}

func TestHandlerServesTheIndexAndOnePage(t *testing.T) {
	h := Handler()
	first := Pages()[0]

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("index status %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "?p="+first.Slug) {
		t.Error("the index does not link its first page")
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/?p="+first.Slug, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("page status %d", rec.Code)
	}
	// safety: the body has to carry the page's own heading, not just a 200.
	if !strings.Contains(rec.Body.String(), "<h1>"+first.Title+"</h1>") {
		t.Errorf("the page response does not render %q as a heading", first.Title)
	}
}

func TestHandlerRejectsAnUnknownSlug(t *testing.T) {
	rec := httptest.NewRecorder()
	Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/?p=nope", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("unknown slug status %d, want 404", rec.Code)
	}
}

// private is what must never reach a page a browser can load. In the host
// pattern the host has to start its token, so the filename .env.local reads as
// a filename rather than a machine on someone's network.
var private = []struct {
	name string
	pat  *regexp.Regexp
}{
	{"a ticket identifier", regexp.MustCompile(`\b[A-Z]{2,}-\d+\b`)},
	{"an absolute home path", regexp.MustCompile(`/(Users|home)/[a-z]`)},
	{"a tailnet or LAN host", regexp.MustCompile("(^|[\\s\"'`(])[\\w-]+\\.(ts\\.net|local)\\b")},
	{"a bearer token or key", regexp.MustCompile(`(?i)\b(api[_-]?key|secret[_-]?key|bearer|password)\s*[:=]\s*\S`)},
}

func TestPagesCarryNothingPrivate(t *testing.T) {
	for _, p := range Pages() {
		for _, rule := range private {
			if m := rule.pat.FindString(p.Body); m != "" {
				t.Errorf("docs page %q contains %s (%q); docs are published, so it cannot ship",
					p.Slug, rule.name, m)
			}
		}
	}
}

func TestPinnedToolsExplainsDirectInstallation(t *testing.T) {
	page, ok := Find("pinned-tools")
	if !ok {
		t.Fatal("missing pinned-tools")
	}
	for _, want := range []string{"xwing tool install --session 7 --repo bitwing", "outside\n`xwing env exec --scratch`", "installer owns its staging directory and process\ncleanup", "environment lock held by exec"} {
		if !strings.Contains(page.Body, want) {
			t.Errorf("installation guidance missing %q", want)
		}
	}
}
