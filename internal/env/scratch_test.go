package env

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/wingstack-dev/xwing/internal/processowner/processownertest"
)

func TestUnsupportedPlatformRefusesScratchCommands(t *testing.T) {
	refusal := processownertest.Refusal(t)
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
	marker := filepath.Join(t.TempDir(), "command-ran")
	err := RunScratch(context.Background(), Session{ID: "scratch-refusal"}, exec.Command("touch", marker))
	if !errors.Is(err, refusal) {
		t.Fatalf("scratch command was not refused: %v", err)
	}
	if _, err = os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused scratch command ran: %v", err)
	}
	if _, err = os.Stat(commandScratchRoot()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refusal created scratch state: %v", err)
	}
}
