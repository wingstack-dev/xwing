package projectenv

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/wingstack-dev/xwing/internal/config"
)

// LandingPolicy declares repository delivery and its verification command.
type LandingPolicy struct {
	BranchPattern    string   `json:"branch_pattern,omitempty" yaml:"branch_pattern,omitempty"`
	Delivery         string   `json:"delivery,omitempty" yaml:"delivery,omitempty"`
	Tracker          string   `json:"tracker,omitempty" yaml:"tracker,omitempty"`
	Branch           string   `json:"branch" yaml:"branch"`
	Verify           string   `json:"verify" yaml:"verify"`
	Push             bool     `json:"push,omitempty" yaml:"push,omitempty"`
	Template         string   `json:"template,omitempty" yaml:"template,omitempty"`
	RequiredSections []string `json:"required_sections,omitempty" yaml:"required_sections,omitempty"`
}

func validateLanding(m Manifest) error {
	policy := m.Landing
	if policy == nil {
		return nil
	}
	if policy.BranchPattern != "" {
		if err := config.ValidateBranchPattern(policy.BranchPattern); err != nil {
			return fmt.Errorf("landing.branch_pattern: %w", err)
		}
	}
	if policy.Delivery != "" && policy.Delivery != "fast-forward" && policy.Delivery != "pull-request" {
		return fmt.Errorf("landing.delivery must be fast-forward or pull-request")
	}
	if policy.Template != "" && (!filepath.IsLocal(policy.Template) || strings.ContainsAny(policy.Template, "\x00\r\n")) {
		return fmt.Errorf("landing.template must be a repository-relative path")
	}
	for _, section := range policy.RequiredSections {
		if strings.TrimSpace(section) == "" || strings.ContainsAny(section, "\r\n") {
			return fmt.Errorf("landing.required_sections needs nonempty heading names")
		}
	}
	if strings.TrimSpace(policy.Branch) == "" || strings.TrimSpace(policy.Branch) != policy.Branch || strings.ContainsAny(policy.Branch, "\x00\r\n") || strings.HasPrefix(policy.Branch, "-") {
		return fmt.Errorf("landing.branch needs a target branch name")
	}
	if !commandName.MatchString(policy.Verify) {
		return fmt.Errorf("landing.verify needs a declared command name")
	}
	if _, exists := m.Commands[policy.Verify]; !exists {
		return fmt.Errorf("landing.verify command %q is not declared", policy.Verify)
	}
	return nil
}
