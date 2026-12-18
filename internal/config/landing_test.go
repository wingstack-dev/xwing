package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadRejectsInvalidLandingVerification(t *testing.T) {
	for _, yaml := range []string{
		"landing: {}\n",
		"landing: {push: true}\n",
		"landing: {verify: ['']}\n",
		"landing: {verify: [git, \"\\0\"]}\n",
	} {
		path := filepath.Join(t.TempDir(), "config.yaml")
		t.Setenv("XWING_CONFIG", path)
		if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "landing.verify") {
			t.Fatalf("Load(%q) = %v", yaml, err)
		}
	}
}
