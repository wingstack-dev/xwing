package main

import (
	"fmt"
	"regexp"
	"strings"
)

var prComments = regexp.MustCompile(`(?s)<!--.*?(?:-->|$)`)

func validatePRSections(body string, required []string) error {
	lines := strings.Split(prComments.ReplaceAllString(body, ""), "\n")
	for _, name := range required {
		active, content, level := false, false, 0
		fence := ""
		for _, line := range lines {
			text := strings.TrimSpace(line)
			if strings.HasPrefix(text, "```") || strings.HasPrefix(text, "~~~") {
				marker := text[:3]
				if fence == "" {
					fence = marker
				} else if strings.HasPrefix(text, fence) {
					fence = ""
				}
				continue
			}
			if fence == "" {
				depth, heading := prHeading(line)
				if depth > 0 {
					if active && depth <= level {
						break
					}
					if strings.EqualFold(heading, strings.TrimSpace(name)) {
						active, level = true, depth
					}
					continue
				}
			}
			if active && text != "" {
				content = true
			}
		}
		if !active {
			return fmt.Errorf("required PR section %q is missing", name)
		}
		if !content {
			return fmt.Errorf("required PR section %q is empty", name)
		}
	}
	return nil
}

func prHeading(line string) (int, string) {
	text := strings.TrimLeft(line, " ")
	if len(line)-len(text) > 3 {
		return 0, ""
	}
	depth := len(text) - len(strings.TrimLeft(text, "#"))
	if depth < 1 || depth > 6 || len(text) <= depth || (text[depth] != ' ' && text[depth] != '\t') {
		return 0, ""
	}
	title := strings.TrimSpace(text[depth:])
	if i := strings.LastIndex(title, " #"); i >= 0 && strings.Trim(title[i:], " #") == "" {
		title = title[:i]
	}
	return depth, title
}
