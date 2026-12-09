package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/wingstack-dev/xwing/internal/env"
)

func dashboardPreviewDelete(ctx context.Context, binary, id string, discard bool) (env.DeleteReport, error) {
	var report env.DeleteReport
	args := []string{"env", "delete", "--dry-run", "--session=id:" + id, "-o", "json"}
	if discard {
		args = append(args, "--discard-work")
	}
	output, err := dashboardCLIOutput(ctx, binary, args)
	if err != nil {
		return report, fmt.Errorf("inspect deletion: %w", err)
	}
	if err := json.Unmarshal([]byte(output), &report); err != nil {
		return report, fmt.Errorf("decode deletion preview: %w", err)
	}
	if report.ID != id {
		return report, fmt.Errorf("deletion preview identity mismatch")
	}
	return report, nil
}

// dashboardCLIOutput runs a read-only CLI command, or binary when set, and
// returns its standard output. Canceling ctx terminates the command.
func dashboardCLIOutput(ctx context.Context, binary string, args []string) (string, error) {
	if binary == "" {
		var err error
		binary, err = os.Executable()
		if err != nil {
			return "", err
		}
		if runtime.GOOS == "linux" {
			binary = "/proc/self/exe"
		}
	}
	command := exec.CommandContext(ctx, binary, args...)
	command.Cancel = func() error { return command.Process.Signal(syscall.SIGTERM) }
	command.WaitDelay = 2 * time.Second
	var output, diagnostics dashboardOutput
	command.Stdout, command.Stderr = &output, &diagnostics
	if err := command.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(diagnostics.String()))
	}
	if output.truncated {
		return "", fmt.Errorf("output exceeds 64 KiB; inspect it through the CLI")
	}
	return output.String(), nil
}
