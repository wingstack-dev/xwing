package config

import (
	"fmt"
	"regexp"
	"strings"
)

// Tracker describes a ticket service. Show returns a JSON object with title and status.
// Its argv supports {key}, {prefix}, and {number}; it runs without a shell.
type Tracker struct {
	Kind string   `yaml:"kind" json:"kind"`
	Link string   `yaml:"link" json:"link"`
	Show []string `yaml:"show,omitempty" json:"show,omitempty"`
}

// Owner supplies workflow defaults for an origin's owner, matched case-insensitively.
type Owner struct {
	Branch   string `yaml:"branch,omitempty" json:"branch,omitempty"`
	Delivery string `yaml:"delivery,omitempty" json:"delivery,omitempty"`
	Tracker  string `yaml:"tracker,omitempty" json:"tracker,omitempty"`
}

// LandingFallback supplies verification and push policy when a repo has no landing policy.
type LandingFallback struct {
	Verify []string `yaml:"verify" json:"verify"`
	Push   bool     `yaml:"push,omitempty" json:"push,omitempty"`
}

var ticketKey = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9]*)-([0-9]+)$`)

// TicketParts validates and splits a tracker key.
func TicketParts(key string) (string, string, error) {
	m := ticketKey.FindStringSubmatch(key)
	if m == nil {
		return "", "", fmt.Errorf("ticket must have a PREFIX-number key")
	}
	return strings.ToUpper(m[1]), m[2], nil
}

// ValidateWorkflow rejects ambiguous tracker and owner definitions.
func (c Config) ValidateWorkflow() error {
	if c.Landing != nil {
		if len(c.Landing.Verify) == 0 || strings.TrimSpace(c.Landing.Verify[0]) == "" {
			return fmt.Errorf("landing.verify needs an executable and optional arguments")
		}
		for _, arg := range c.Landing.Verify {
			if strings.ContainsRune(arg, 0) {
				return fmt.Errorf("landing.verify arguments cannot contain NUL")
			}
		}
	}
	seen := map[string]bool{}
	for prefix, t := range c.Trackers {
		if _, _, err := TicketParts(prefix + "-1"); err != nil {
			return fmt.Errorf("invalid tracker prefix %q", prefix)
		}
		key := strings.ToUpper(prefix)
		if seen[key] {
			return fmt.Errorf("duplicate tracker prefix %q", prefix)
		}
		seen[key] = true
		if strings.TrimSpace(t.Kind) == "" || strings.TrimSpace(t.Link) == "" {
			return fmt.Errorf("trackers.%s needs kind and link", prefix)
		}
		if len(t.Show) > 0 && strings.TrimSpace(t.Show[0]) == "" {
			return fmt.Errorf("trackers.%s.show needs an executable", prefix)
		}
	}
	seen = map[string]bool{}
	for name, o := range c.Owners {
		key := strings.ToLower(name)
		if name == "" || strings.ContainsAny(name, "/ \t\n") || seen[key] {
			return fmt.Errorf("invalid or duplicate owner %q", name)
		}
		seen[key] = true
		if o.Branch != "" {
			if err := ValidateBranchPattern(o.Branch); err != nil {
				return fmt.Errorf("owners.%s.branch: %w", name, err)
			}
		}
		if o.Delivery != "" && o.Delivery != "fast-forward" && o.Delivery != "pull-request" {
			return fmt.Errorf("owners.%s.delivery must be fast-forward or pull-request", name)
		}
		if o.Tracker != "" {
			if _, _, err := TicketParts(o.Tracker + "-1"); err != nil {
				return fmt.Errorf("owners.%s.tracker: %w", name, err)
			}
		}
	}
	return nil
}

// ValidateBranchPattern requires a ticket identity and at most one slug wildcard.
func ValidateBranchPattern(pattern string) error {
	if !strings.Contains(pattern, "{ticket}") && !strings.Contains(pattern, "{number}") {
		return fmt.Errorf("branch pattern needs {ticket} or {number}")
	}
	if strings.Count(pattern, "{slug}") > 1 {
		return fmt.Errorf("branch pattern accepts at most one {slug}")
	}
	remaining := strings.NewReplacer("{ticket}", "ticket", "{prefix}", "prefix", "{number}", "1", "{slug}", "slug").Replace(pattern)
	if strings.ContainsAny(remaining, "{} \t\r\n") || strings.HasPrefix(remaining, "-") {
		return fmt.Errorf("invalid branch pattern %q", pattern)
	}
	return nil
}
