package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/wingstack-dev/xwing/internal/env"
)

func TestMain(m *testing.M) {
	// safety: tests often run inside an agent harness, whose identity would add events to every environment a built binary touches.
	env.ForgetAgent()
	// safety: linking tickets and pull requests reads the developer's real bitwing ledger and GitHub; tests that need them install fakes.
	tools, err := os.MkdirTemp("", "xwing-test-tools-*")
	if err != nil {
		panic(err)
	}
	for _, name := range []string{"bitwing", "gh"} {
		if err := os.WriteFile(filepath.Join(tools, name), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
			panic(err)
		}
	}
	_ = os.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))
	// safety: commands read maintenance settings and repositories from config, so the developer's own must not reach tests.
	_ = os.Setenv("XWING_CONFIG", filepath.Join(tools, "absent-config.yaml"))
	code := m.Run()
	_ = os.RemoveAll(tools)
	os.Exit(code)
}
