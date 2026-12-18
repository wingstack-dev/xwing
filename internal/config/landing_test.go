package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLandingDefaultsPreserveMachineVetoAndInlineVerification(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XWING_CONFIG", filepath.Join(dir, "config.yaml"))
	policy := filepath.Join(dir, "landing.yaml")
	if err := os.WriteFile(policy, []byte("verify: [false]\ndisable_fast_forward: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Landing: &LandingFallback{Verify: []string{"true"}, Push: true}}
	got, err := cfg.LandingDefaults()
	if err != nil || !slices.Equal(got.Verify, []string{"true"}) || !got.Push || got.CheckFastForward() == nil {
		t.Fatalf("LandingDefaults() = %+v, %v", got, err)
	}
	if err := os.Remove(policy); err != nil {
		t.Fatal(err)
	}
	got, err = cfg.LandingDefaults()
	if err != nil || got != cfg.Landing || got.CheckFastForward() != nil {
		t.Fatalf("LandingDefaults() with an absent file = %+v, %v", got, err)
	}
	if err := os.Symlink(filepath.Join(dir, "missing.yaml"), policy); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.LandingDefaults(); err == nil {
		t.Fatal("LandingDefaults ignored a dangling machine policy")
	}
}

func TestLandingDefaultsRejectsInvalidMachinePolicy(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XWING_CONFIG", filepath.Join(dir, "config.yaml"))
	for _, data := range []string{"", "disable_extra: true\n", "verify: [true]\n---\nverify: [false]\n"} {
		if err := os.WriteFile(filepath.Join(dir, "landing.yaml"), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := (Config{}).LandingDefaults(); err == nil {
			t.Fatalf("LandingDefaults accepted invalid machine policy %q", data)
		}
	}
}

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
