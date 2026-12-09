// Package buildmeta records the checkout used by native builds, including linked worktrees.
package buildmeta

import (
	"fmt"
	"os/exec"
	"runtime/debug"
	"strings"

	"github.com/wingstack-dev/xwing/internal/gitenv"
)

var commitTime, artifactIdentity string

// Read returns native build metadata, falling back to the Go toolchain's stamp.
func Read() (commit, stamp string, dirty bool) {
	if artifactIdentity != "" {
		fields := strings.Split(artifactIdentity, ":")
		if len(fields) == 4 {
			return fields[1], commitTime, fields[2] == "true"
		}
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "", "", false
	}
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			commit = s.Value
		case "vcs.time":
			stamp = s.Value
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	return commit, stamp, dirty
}

// Command prepares a Go build or install with the named checkout's identity.
// Git ignores exclude generated artifacts; every remaining change marks the build dirty.
func Command(dir string, args ...string) (*exec.Cmd, error) {
	if len(args) == 0 || (args[0] != "build" && args[0] != "install") {
		return nil, fmt.Errorf("expected Go build or install")
	}
	rev, err := git(dir, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return nil, fmt.Errorf("build revision: %w", err)
	}
	stamp, err := git(dir, "show", "-s", "--format=%cI", rev)
	if err != nil {
		return nil, fmt.Errorf("build time: %w", err)
	}
	status, err := git(dir, "status", "--porcelain", "--untracked-files=normal")
	if err != nil {
		return nil, fmt.Errorf("build status: %w", err)
	}
	dirty := "false"
	if status != "" {
		dirty = "true"
	}
	flags := "-X github.com/wingstack-dev/xwing/internal/buildmeta.commitTime=" + stamp + " -X github.com/wingstack-dev/xwing/internal/buildmeta.artifactIdentity=xwing-build-identity:" + rev + ":" + dirty + ":end"
	buildArgs := append([]string{args[0], "-ldflags", flags}, args[1:]...)
	cmd := exec.Command("go", buildArgs...)
	cmd.Dir = dir
	cmd.Env = append(gitenv.Environ(), "GOWORK=off")
	return cmd, nil
}

func git(dir string, args ...string) (string, error) {
	cmd := gitenv.Command(dir, args...)
	cmd.Env = append(cmd.Env, "GOWORK=off", "GIT_OPTIONAL_LOCKS=0")
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}
