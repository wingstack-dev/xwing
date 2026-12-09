package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMaintenanceStorageBudgetDefaultsAndLoadsOverrides(t *testing.T) {
	if got := (Maintenance{}).WithDefaults().StorageProtectHours; got != 24 {
		t.Fatalf("storage protect default = %d", got)
	}
	if got := (Maintenance{}).WithDefaults().StorageMaxGB; got != 100 {
		t.Fatalf("default storage budget = %d, want 100", got)
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	t.Setenv("XWING_CONFIG", path)
	if err := os.WriteFile(path, []byte("maintenance:\n  storage_max_gb: 12\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load()
	if err != nil || cfg.Maintenance.WithDefaults().StorageMaxGB != 12 {
		t.Fatalf("configured storage budget = %+v, %v", cfg.Maintenance, err)
	}
}
