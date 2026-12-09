// Package docs holds xwing's user documentation and renders it for the CLI and the
// on-demand web view. The pages live beside this package because //go:embed reads
// only its own package tree.
package docs

import (
	"embed"
	"sort"
	"strings"
)

//go:embed pages/*.md
var pagesFS embed.FS

type Page struct {
	Slug  string `json:"slug"`
	Title string `json:"title"`
	Blurb string `json:"blurb"`
	Body  string `json:"body"`
}

// order is the reading order of the index. A page missing from it still loads by
// slug and sorts after the ordered ones.
var order = []string{"overview", "dashboard", "environments", "project-config", "handoffs", "pinned-tools", "staying-current", "roadmap"}

var pages = load()

func load() map[string]Page {
	out := map[string]Page{}
	entries, _ := pagesFS.ReadDir("pages")
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".md") {
			continue
		}
		body, err := pagesFS.ReadFile("pages/" + name)
		if err != nil {
			continue
		}
		slug := strings.TrimSuffix(name, ".md")
		title, blurb := titleAndBlurb(string(body))
		out[slug] = Page{Slug: slug, Title: title, Blurb: blurb, Body: string(body)}
	}
	return out
}

func Pages() []Page {
	seen := map[string]bool{}
	out := make([]Page, 0, len(pages))
	for _, slug := range order {
		if p, ok := pages[slug]; ok {
			out = append(out, p)
			seen[slug] = true
		}
	}
	rest := make([]string, 0, len(pages))
	for slug := range pages {
		if !seen[slug] {
			rest = append(rest, slug)
		}
	}
	sort.Strings(rest)
	for _, slug := range rest {
		out = append(out, pages[slug])
	}
	return out
}

func Find(slug string) (Page, bool) {
	p, ok := pages[slug]
	return p, ok
}

// titleAndBlurb degrades to empty rather than erroring, so a malformed page still
// loads.
func titleAndBlurb(md string) (title, blurb string) {
	lines := strings.Split(md, "\n")
	i := 0
	for ; i < len(lines); i++ {
		if strings.HasPrefix(lines[i], "# ") {
			title = strings.TrimSpace(lines[i][2:])
			i++
			break
		}
	}
	for i < len(lines) && strings.TrimSpace(lines[i]) == "" {
		i++
	}
	var b []string
	for i < len(lines) && strings.TrimSpace(lines[i]) != "" {
		b = append(b, strings.TrimSpace(lines[i]))
		i++
	}
	return title, stripInline(strings.Join(b, " "))
}

func stripInline(s string) string {
	s = strings.ReplaceAll(s, "**", "")
	s = strings.ReplaceAll(s, "`", "")
	return s
}
