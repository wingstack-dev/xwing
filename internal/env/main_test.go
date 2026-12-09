package env

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/wingstack-dev/xwing/internal/processowner"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == processowner.HelperArgument {
		os.Exit(processowner.Main())
	}
	// safety: tests often run inside an agent harness, whose identity would stamp every recorded event.
	ForgetAgent()
	// safety: lifecycle reads maintenance settings, so the user's own config must not reach tests.
	config, err := os.MkdirTemp("", "xwing-env-config")
	if err != nil {
		panic(err)
	}
	os.Setenv("XWING_CONFIG", filepath.Join(config, "absent.yaml"))
	code := m.Run()
	os.RemoveAll(config)
	os.Exit(code)
}
