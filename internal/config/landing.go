package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

func (policy *LandingFallback) validate() error {
	if policy == nil {
		return nil
	}
	if len(policy.Verify) == 0 {
		if policy.DisableFastForward {
			return nil
		}
		return fmt.Errorf("landing.verify needs an executable and optional arguments")
	}
	if strings.TrimSpace(policy.Verify[0]) == "" {
		return fmt.Errorf("landing.verify needs an executable and optional arguments")
	}
	for _, arg := range policy.Verify {
		if strings.ContainsRune(arg, 0) {
			return fmt.Errorf("landing.verify arguments cannot contain NUL")
		}
	}
	return nil
}

// CheckFastForward refuses a fast-forward when the machine policy disables it.
func (policy *LandingFallback) CheckFastForward() error {
	if policy != nil && policy.DisableFastForward {
		return fmt.Errorf("fast-forward landing is disabled by the machine configuration")
	}
	return nil
}

// LandingDefaults resolves the local configuration and its optional machine defaults file.
func (c Config) LandingDefaults() (*LandingFallback, error) {
	path := filepath.Join(filepath.Dir(Path()), "landing.yaml")
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		if _, statErr := os.Lstat(path); os.IsNotExist(statErr) {
			return c.Landing, nil
		}
	}
	if err != nil {
		return nil, fmt.Errorf("read machine landing policy %s: %w", path, err)
	}
	var defaults LandingFallback
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&defaults); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("read %s: expected exactly one YAML document", path)
	}
	if err := defaults.validate(); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if c.Landing != nil {
		disableFastForward := defaults.DisableFastForward || c.Landing.DisableFastForward
		defaults = *c.Landing
		defaults.DisableFastForward = disableFastForward
	}
	return &defaults, nil
}
