package docs

import (
	"html"
	"html/template"
	"strings"
)

// HTML renders the page body to HTML. All text is escaped; only the tags this
// function emits are trusted. The renderer covers ATX headings, blank-line
// paragraphs, `-` bullets, fenced code, and the inline set; anything outside
// that renders as plain text.
func (p Page) HTML() template.HTML {
	var b strings.Builder
	inList, inCode := false, false
	var para []string
	var item []string

	flushPara := func() {
		if len(para) > 0 {
			b.WriteString("<p>" + renderInline(strings.Join(para, " ")) + "</p>\n")
			para = para[:0]
		}
	}
	flushItem := func() {
		if len(item) > 0 {
			b.WriteString("<li>" + renderInline(strings.Join(item, " ")) + "</li>\n")
			item = item[:0]
		}
	}
	closeList := func() {
		flushItem()
		if inList {
			b.WriteString("</ul>\n")
			inList = false
		}
	}

	for _, line := range strings.Split(p.Body, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			flushPara()
			if inCode {
				b.WriteString("</code></pre>\n")
				inCode = false
			} else {
				closeList()
				b.WriteString("<pre><code>")
				inCode = true
			}
			continue
		}
		if inCode {
			b.WriteString(html.EscapeString(line))
			b.WriteByte('\n')
			continue
		}

		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "":
			flushPara()
			closeList()
		case strings.HasPrefix(trimmed, "### "):
			flushPara()
			closeList()
			b.WriteString("<h3>" + renderInline(trimmed[4:]) + "</h3>\n")
		case strings.HasPrefix(trimmed, "## "):
			flushPara()
			closeList()
			b.WriteString("<h2>" + renderInline(trimmed[3:]) + "</h2>\n")
		case strings.HasPrefix(trimmed, "# "):
			flushPara()
			closeList()
			b.WriteString("<h1>" + renderInline(trimmed[2:]) + "</h1>\n")
		case strings.HasPrefix(trimmed, "- "):
			flushPara()
			flushItem()
			if !inList {
				b.WriteString("<ul>\n")
				inList = true
			}
			item = append(item, trimmed[2:])
		default:
			// safety: inside a list this line wraps the bullet above; read as a paragraph it would
			// split that bullet and put a <p> inside the <ul>.
			if inList {
				item = append(item, trimmed)
			} else {
				para = append(para, trimmed)
			}
		}
	}
	flushPara()
	closeList()
	if inCode {
		b.WriteString("</code></pre>\n")
	}
	return template.HTML(b.String())
}

// renderInline escapes text, then applies `code`, **bold**, and [text](url).
// Escape first so no source character can forge a tag; inline code before bold so
// a ** inside backticks stays literal.
func renderInline(s string) string {
	s = html.EscapeString(s)
	s = replaceDelimited(s, "`", "<code>", "</code>")
	s = replaceDelimited(s, "**", "<strong>", "</strong>")
	return renderLinks(s)
}

// replaceDelimited leaves an unpaired trailing delimiter as literal text.
func replaceDelimited(s, delim, open, closing string) string {
	var b strings.Builder
	for {
		i := strings.Index(s, delim)
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		j := strings.Index(s[i+len(delim):], delim)
		if j < 0 {
			b.WriteString(s)
			return b.String()
		}
		b.WriteString(s[:i])
		b.WriteString(open + s[i+len(delim):i+len(delim)+j] + closing)
		s = s[i+len(delim)+j+len(delim):]
	}
}

// renderLinks drops the anchor for any href safeHref rejects, so the text still
// reads.
func renderLinks(s string) string {
	var b strings.Builder
	for {
		open := strings.IndexByte(s, '[')
		if open < 0 {
			b.WriteString(s)
			return b.String()
		}
		closeIdx := strings.IndexByte(s[open:], ']')
		if closeIdx < 0 || open+closeIdx+1 >= len(s) || s[open+closeIdx+1] != '(' {
			b.WriteString(s[:open+1])
			s = s[open+1:]
			continue
		}
		closeIdx += open
		paren := strings.IndexByte(s[closeIdx:], ')')
		if paren < 0 {
			b.WriteString(s[:closeIdx+1])
			s = s[closeIdx+1:]
			continue
		}
		paren += closeIdx
		text, href := s[open+1:closeIdx], s[closeIdx+2:paren]
		b.WriteString(s[:open])
		if safeHref(href) {
			b.WriteString(`<a href="` + href + `">` + text + `</a>`)
		} else {
			b.WriteString(text)
		}
		s = s[paren+1:]
	}
}

// safeHref allows only site-local and http(s) links. href is already HTML-escaped
// by renderInline, so this bars the dangerous schemes on top of that.
func safeHref(href string) bool {
	// safety: judge the target the browser will resolve, so every spelling of an authority is
	// one case rather than one prefix test each.
	href = normalizedHref(href)
	// safety: two leading slashes start an authority, which the leading-slash test alone reads
	// as site-local.
	if strings.HasPrefix(href, "//") {
		return false
	}
	return strings.HasPrefix(href, "/") ||
		strings.HasPrefix(href, "https://") ||
		strings.HasPrefix(href, "http://")
}

// normalizedHref rewrites an href into the form a WHATWG URL parser reads before
// it decides where the target points, collapsing every spelling of an offsite
// authority -- //host, /\host, leading spaces, embedded tabs -- onto the one //.
func normalizedHref(href string) string {
	href = strings.TrimFunc(href, func(r rune) bool { return r <= ' ' })
	href = strings.NewReplacer("\t", "", "\n", "", "\r", "").Replace(href)
	return strings.ReplaceAll(href, `\`, "/")
}
