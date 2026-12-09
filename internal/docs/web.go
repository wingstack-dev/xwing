package docs

import (
	"html/template"
	"net/http"
)

// Handler serves the index on its mount path and one page at `?p=<slug>`. The
// query-string form keeps it indifferent to where it is mounted.
func Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if slug := r.URL.Query().Get("p"); slug != "" {
			p, ok := Find(slug)
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_ = tmpl.ExecuteTemplate(w, "missing", slug)
				return
			}
			_ = tmpl.ExecuteTemplate(w, "page", map[string]any{
				"Title": p.Title,
				"Body":  p.HTML(),
			})
			return
		}
		_ = tmpl.ExecuteTemplate(w, "index", Pages())
	})
}

var tmpl = template.Must(template.New("docs").Parse(pageHTML))

// The palette is inline: a docs view that fetched a stylesheet would stop working
// the moment it is read somewhere the network is not.
const pageHTML = `
{{define "head"}}<!doctype html>
<html lang="en"><head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.}} - xwing docs</title>
<link rel="icon" href="data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='-5 -5 50 38'%3E%3Cg fill='%23a3e635'%3E%3Cpath opacity='.95' d='M1.6 21.8c9.4.5 16.6-1.8 22-7.1 3-3 5-6.9 6.3-11.8.6 4.7 1.6 8 3.2 10 1.6 2 3.9 3.2 6.9 3.6-3.2 2.4-6.6 4.2-10.2 5.4-6.8 2.2-15.1 2.5-28.2-.1Z'/%3E%3Cpath opacity='.55' d='M6 24.4c7.6.2 13.4-1.4 17.7-5 2.2-1.9 3.9-4.4 5-7.6.3 3 .9 5.1 1.9 6.4-4.8 3.9-10 6.1-15.9 6.7-2.9.3-5.8.1-8.7-.5Z'/%3E%3Cpath d='M7 7H0v7M32 21h7v-7' fill='none' stroke='%23a3e635' stroke-width='2.5' stroke-linecap='round'/%3E%3C/g%3E%3C/svg%3E">
<style>
:root{
--bg:#0c0d11;--panel:#161923;--border:rgba(255,255,255,.09);
--text:#ece9e4;--muted:#9aa2b1;--faint:#6b7280;
--accent:#a3e635;--accent-2:#d9f99d;--glow:rgba(163,230,53,.30);
--radius:16px;--radius-sm:11px;
--shadow:0 1px 0 rgba(255,255,255,.03),0 10px 30px -12px rgba(0,0,0,.6);
--font:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,"Helvetica Neue",Arial,sans-serif;
--mono:ui-monospace,SFMono-Regular,"SF Mono",Menlo,Consolas,monospace;
}
@media (prefers-color-scheme:light){:root{
--bg:#f4f1ea;--panel:#fff;--border:rgba(30,20,10,.12);
--text:#1d1a15;--muted:#5f636c;--faint:#8b8f98;
--accent:#4d7c0f;--accent-2:#65a30d;--glow:rgba(77,124,15,.22);
--shadow:0 1px 0 rgba(255,255,255,.6),0 12px 28px -16px rgba(60,40,20,.4);
}}
*{box-sizing:border-box}
body{margin:0;background:var(--bg);color:var(--text);font:16px/1.65 var(--font)}
header,main{max-width:820px;margin:0 auto;padding:0 20px}
header{display:flex;align-items:center;gap:10px;height:64px}
.brand{display:flex;align-items:center;gap:8px;font-weight:800;font-size:20px;
letter-spacing:.2px;color:var(--text);text-decoration:none}
.brand b{color:var(--accent)}
.brand svg{width:26px;height:18px;color:var(--accent);
filter:drop-shadow(0 3px 8px var(--glow))}
.tagline{margin-left:auto;font-size:12px;color:var(--faint)}
main{padding-bottom:80px}
h1{font-size:28px;line-height:1.25;margin:24px 0 8px}
h2{font-size:20px;margin:32px 0 8px}
h3{font-size:16px;margin:24px 0 6px;color:var(--muted)}
p,li{color:var(--text)}
code{font:13px/1.5 var(--mono);background:var(--panel);
border:1px solid var(--border);border-radius:6px;padding:1px 5px}
pre{background:var(--panel);border:1px solid var(--border);
border-radius:var(--radius-sm);padding:14px 16px;overflow-x:auto}
pre code{background:none;border:0;padding:0;font-size:13px}
a{color:var(--accent)}
.card{display:block;background:var(--panel);border:1px solid var(--border);
border-radius:var(--radius);box-shadow:var(--shadow);padding:16px 18px;
margin:12px 0;text-decoration:none}
.card:hover{border-color:var(--accent)}
.card .t{font-weight:700;color:var(--text)}
.card .b{color:var(--muted);font-size:14px;margin-top:4px}
.back{display:inline-block;margin:20px 0 0;color:var(--muted);
text-decoration:none;font-size:14px}
</style></head><body>
<header><a class="brand" href="?">
<svg viewBox="-5 -5 50 38" fill="currentColor" aria-hidden="true"><path opacity=".95" d="M1.6 21.8c9.4.5 16.6-1.8 22-7.1 3-3 5-6.9 6.3-11.8.6 4.7 1.6 8 3.2 10 1.6 2 3.9 3.2 6.9 3.6-3.2 2.4-6.6 4.2-10.2 5.4-6.8 2.2-15.1 2.5-28.2-.1Z"/><path opacity=".55" d="M6 24.4c7.6.2 13.4-1.4 17.7-5 2.2-1.9 3.9-4.4 5-7.6.3 3 .9 5.1 1.9 6.4-4.8 3.9-10 6.1-15.9 6.7-2.9.3-5.8.1-8.7-.5Z"/><path d="M7 7H0v7M32 21h7v-7" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round"/></svg>x<b>wing</b></a>
<span class="tagline">optional local work sessions · docs</span></header>
<main>{{end}}
{{define "foot"}}</main></body></html>{{end}}

{{define "index"}}{{template "head" "docs"}}
<h1>xwing docs</h1>
{{range .}}<a class="card" href="?p={{.Slug}}">
<div class="t">{{.Title}}</div><div class="b">{{.Blurb}}</div></a>{{end}}
{{template "foot"}}{{end}}

{{define "page"}}{{template "head" .Title}}
{{.Body}}
<a class="back" href="?">← all docs</a>
{{template "foot"}}{{end}}

{{define "missing"}}{{template "head" "not found"}}
<h1>No such page</h1>
<p>xwing has no doc page called <code>{{.}}</code>.</p>
<a class="back" href="?">← all docs</a>
{{template "foot"}}{{end}}
`
