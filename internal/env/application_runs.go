package env

import "path/filepath"

// ApplicationRunsRoot keeps retained run data outside movable worktrees.
func ApplicationRunsRoot() string {
	home := Home()
	if absolute, err := filepath.Abs(home); err == nil {
		home = absolute
	}
	if real, err := filepath.EvalSymlinks(home); err == nil {
		home = real
	}
	return filepath.Join(home, "runs")
}
