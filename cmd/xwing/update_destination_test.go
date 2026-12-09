package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadOnlyInstallDestinationUsesGoConfigurationWithoutRunningGo(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("GOENV", "off")
	t.Setenv("GOBIN", "")
	t.Setenv("GOPATH", filepath.Join(home, "packages"))
	t.Setenv("GOROOT", filepath.Join(home, "distribution"))
	if err := os.Mkdir(filepath.Join(home, "distribution"), 0o700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(home, "go-ran")
	stub := filepath.Join(home, "go")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\ntouch '"+marker+"'\nexit 99\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", home+string(os.PathListSeparator)+os.Getenv("PATH"))
	path, reason := readOnlyInstallPath("xwing")
	if reason != "" || path != filepath.Join(home, "packages", "bin", "xwing") {
		t.Fatalf("GOPATH resolution: %q %q", path, reason)
	}
	envfile := filepath.Join(home, "go.env")
	t.Setenv("GOENV", envfile)
	if err := os.WriteFile(envfile, []byte("GOBIN="+filepath.Join(home, "config-bin")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	path, reason = readOnlyInstallPath("xwing")
	if reason != "" || path != filepath.Join(home, "config-bin", "xwing") {
		t.Fatalf("GOENV resolution: %q %q", path, reason)
	}
	t.Setenv("GOBIN", filepath.Join(home, "explicit-bin"))
	path, reason = readOnlyInstallPath("xwing")
	if reason != "" || path != filepath.Join(home, "explicit-bin", "xwing") {
		t.Fatalf("explicit resolution: %q %q", path, reason)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("read-only resolution executed Go")
	}
}
