// Package gitenv builds process environments safe for running git against a chosen
// repository, whatever repository the current process was launched from.
package gitenv

import (
	"context"
	"os"
	"os/exec"
	"strings"
)

// A git hook exports these to bind a process to its repository, and anything the
// hook launches inherits them; an inherited GIT_DIR would silently override
// `git -C <path>`.
var bindingVars = []string{
	"GIT_DIR",
	"GIT_WORK_TREE",
	"GIT_INDEX_FILE",
	"GIT_PREFIX",
	"GIT_COMMON_DIR",
	"GIT_OBJECT_DIRECTORY",
	"GIT_ALTERNATE_OBJECT_DIRECTORIES",
	"GIT_NAMESPACE",
	"GIT_QUARANTINE_PATH",
}

// Command builds `git -C dir args...` with the repository-binding variables already
// removed. An empty dir omits -C, for the commands whose repository is the working
// directory or an operand. Callers own everything else -- output disposition, extra
// -c flags, additional environment appended to cmd.Env.
func Command(dir string, args ...string) *exec.Cmd {
	return CommandContext(context.Background(), dir, args...)
}

// CommandContext is Command bound to ctx, so canceling ctx kills the child.
func CommandContext(ctx context.Context, dir string, args ...string) *exec.Cmd {
	if dir != "" {
		args = append([]string{"-C", dir}, args...)
	}
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = Environ()
	return cmd
}

// Environ returns os.Environ() with the repository-binding GIT_* variables removed.
// Prefer Command; reach for Environ only when an exec.Cmd is built elsewhere.
func Environ() []string {
	ambient := os.Environ()
	out := make([]string, 0, len(ambient))
	for _, kv := range ambient {
		drop := false
		for _, name := range bindingVars {
			if strings.HasPrefix(kv, name+"=") {
				drop = true
				break
			}
		}
		if !drop {
			out = append(out, kv)
		}
	}
	return out
}
