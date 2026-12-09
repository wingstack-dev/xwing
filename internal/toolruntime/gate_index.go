package toolruntime

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/wingstack-dev/xwing/internal/gitenv"
)

const gateIndexEnv = "SPARKWING_GATE_INDEX"

func validatedGateIndex(s Spec) (string, error) {
	path := os.Getenv(gateIndexEnv)
	if s.Tool != "sparkwing" || path == "" {
		return "", nil
	}
	fail := func(reason string) (string, error) {
		return "", fmt.Errorf("candidate gate index is unsupported: %s; use the caller repository's native Git index, or unset SPARKWING_GATE_INDEX before passing --index", reason)
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return fail("SPARKWING_GATE_INDEX must be a clean absolute path")
	}
	if err := noSymlink(path); err != nil {
		return fail(err.Error())
	}
	name := filepath.Base(path)
	if name != "index" && name != "index.lock" {
		number := strings.TrimSuffix(strings.TrimPrefix(name, "next-index-"), ".lock")
		if !strings.HasPrefix(name, "next-index-") || !strings.HasSuffix(name, ".lock") {
			return fail("unrecognized native index filename")
		}
		if _, err := strconv.ParseUint(number, 10, 64); err != nil {
			return fail("unrecognized path-commit index filename")
		}
	}
	before, err := os.Lstat(path)
	if err != nil {
		return fail(err.Error())
	}
	if !before.Mode().IsRegular() {
		return fail("index must be an existing regular file")
	}
	f, err := openIndexFile(path)
	if err != nil {
		return fail(err.Error())
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(before, info) {
		return fail("index must be an existing regular file")
	}
	var header [4]byte
	if _, err := io.ReadFull(f, header[:]); err != nil || string(header[:]) != "DIRC" {
		return fail("file is not a Git index")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := gitenv.CommandContext(ctx, workingDir(s), "rev-parse", "--absolute-git-dir")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_OPTIONAL_LOCKS=0"}
	cmd.WaitDelay = 100 * time.Millisecond
	out, err := cmd.Output()
	if err != nil {
		return fail("caller working directory is not an available Git repository")
	}
	gitDir, err := filepath.EvalSymlinks(strings.TrimSpace(string(out)))
	if err != nil {
		return fail(err.Error())
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return fail(err.Error())
	}
	if parent != gitDir {
		return fail("index belongs to another repository")
	}
	check := gitenv.CommandContext(ctx, workingDir(s), "-c", "core.fsmonitor=false", "ls-files", "--cached", "--stage", "-z")
	check.Env = append(cmd.Env, "GIT_INDEX_FILE="+path)
	check.Stdout = io.Discard
	check.Stderr = io.Discard
	check.WaitDelay = 100 * time.Millisecond
	if err := check.Run(); err != nil {
		if ctx.Err() != nil {
			return fail("Git index validation timed out")
		}
		return fail("Git rejected a malformed or unreadable index")
	}
	after, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, after) || info.Size() != after.Size() || !info.ModTime().Equal(after.ModTime()) {
		return fail("index changed during validation")
	}
	return path, nil
}
