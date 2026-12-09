package staleness

import "strings"

// Change is one commit in an update range, classified by its Conventional Commits
// subject. Type is "" when the subject is not conventional; Breaking is set by a
// `!` or a `BREAKING CHANGE:` footer, whose text becomes BreakingBody.
type Change struct {
	Hash         string
	Type         string
	Subject      string
	Breaking     bool
	BreakingBody string
}

// Changes lists the commits in the git range from..to at dir, newest first. xwing
// has no release tags, so the installed binary's build commit and the target
// commit bound the range. A downgrade passes the older commit as to. An empty
// range yields an empty slice; a from the checkout lacks is a git error.
func Changes(dir, from, to string) ([]Change, error) {
	// safety: US (\x1f) and RS (\x1e) separators keep a subject or body carrying newlines from
	// being read as a field or record boundary.
	const fmtStr = "--format=%H%x1f%s%x1f%b%x1e"
	rng := from + ".." + to
	out, err := gitOut(dir, "log", fmtStr, rng)
	if err != nil {
		return nil, err
	}
	var changes []Change
	for _, rec := range strings.Split(out, "\x1e") {
		rec = strings.Trim(rec, "\n")
		if rec == "" {
			continue
		}
		fields := strings.SplitN(rec, "\x1f", 3)
		if len(fields) < 2 {
			continue
		}
		body := ""
		if len(fields) == 3 {
			body = fields[2]
		}
		typ, breaking, note := classify(fields[1], body)
		changes = append(changes, Change{
			Hash:         fields[0],
			Type:         typ,
			Subject:      fields[1],
			Breaking:     breaking,
			BreakingBody: note,
		})
	}
	return changes, nil
}

// classify takes the type as the token before the first colon, minus `(scope)` and
// a trailing `!`. A `!` before the colon or a `BREAKING CHANGE:` footer marks the
// change breaking, and the footer's text is the note.
func classify(subject, body string) (typ string, breaking bool, note string) {
	if i := strings.IndexByte(subject, ':'); i > 0 {
		prefix := subject[:i]
		if strings.HasSuffix(prefix, "!") {
			breaking = true
			prefix = strings.TrimSuffix(prefix, "!")
		}
		if p := strings.IndexByte(prefix, '('); p >= 0 {
			prefix = prefix[:p]
		}
		typ = strings.TrimSpace(prefix)
	}
	for _, line := range strings.Split(body, "\n") {
		l := strings.TrimSpace(line)
		for _, marker := range []string{"BREAKING CHANGE:", "BREAKING-CHANGE:"} {
			if strings.HasPrefix(l, marker) {
				breaking = true
				note = strings.TrimSpace(strings.TrimPrefix(l, marker))
			}
		}
	}
	return typ, breaking, note
}

// CompareURL derives a browsable compare URL for from..to from dir's `origin`
// remote. It returns "" when there is no origin or its URL is not a recognizable
// https/ssh git host.
func CompareURL(dir, from, to string) string {
	remote, err := gitOut(dir, "remote", "get-url", "origin")
	if err != nil {
		return ""
	}
	base := remoteToHTTPS(remote)
	if base == "" {
		return ""
	}
	return base + "/compare/" + from + "..." + to
}

// remoteToHTTPS normalizes the common git remote URL forms to an https base with
// no trailing ".git", returning "" for anything it doesn't recognize.
func remoteToHTTPS(remote string) string {
	remote = strings.TrimSpace(remote)
	remote = strings.TrimSuffix(remote, ".git")
	switch {
	case strings.HasPrefix(remote, "https://"), strings.HasPrefix(remote, "http://"):
		return remote
	case strings.HasPrefix(remote, "ssh://"):
		rest := strings.TrimPrefix(remote, "ssh://")
		rest = strings.TrimPrefix(rest, "git@")
		host, path, ok := strings.Cut(rest, "/")
		if !ok {
			return ""
		}
		return "https://" + host + "/" + path
	case strings.HasPrefix(remote, "git@"):
		rest := strings.TrimPrefix(remote, "git@")
		host, path, ok := strings.Cut(rest, ":")
		if !ok {
			return ""
		}
		return "https://" + host + "/" + path
	}
	return ""
}
