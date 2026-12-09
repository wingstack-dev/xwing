package toolstore

import (
	"os"
	"path/filepath"
	"time"
)

type GCResult struct {
	// StaleRefs are references dropped because the worktree that took them is
	// gone, as "<tool>@<rev> <worktree>".
	StaleRefs []string `json:"stale_refs,omitempty"`
	// Marked are revisions seen unreferenced for the first time. They are kept.
	Marked []string `json:"marked,omitempty"`
	// Deleted are revisions removed: unreferenced, not current, and marked
	// longer ago than the grace period.
	Deleted []string `json:"deleted,omitempty"`
	// Held are revisions kept because something still resolves them, as
	// "<tool>@<rev> current" or "<tool>@<rev> refs=N".
	Held  []string `json:"held,omitempty"`
	Freed int64    `json:"freed_bytes"`
}

// GC reclaims revisions nothing references. A sweep only marks an unreferenced
// revision with the time it first saw it and deletes it on a later sweep if it is
// still unreferenced and the mark aged past grace; taking a pin removes the mark.
// That two-phase split closes the window between deciding a revision is unused and
// deleting it. The current revision and any live reference are never collected; a
// reference whose worktree is gone is not live and is dropped first.
func GC(grace time.Duration, now time.Time) (GCResult, error) {
	var res GCResult
	tools, err := Tools()
	if err != nil {
		return res, err
	}
	for _, tool := range tools {
		cur, err := Current(tool)
		if err != nil {
			return res, err
		}
		revs, err := Revisions(tool)
		if err != nil {
			return res, err
		}
		for _, r := range revs {
			live, dropped, err := sweepRefs(tool, r.Rev)
			if err != nil {
				return res, err
			}
			for _, d := range dropped {
				res.StaleRefs = append(res.StaleRefs, tool+"@"+shortRev(r.Rev)+" "+d)
			}
			switch {
			case r.Rev == cur:
				res.Held = append(res.Held, tool+"@"+shortRev(r.Rev)+" current")
				_ = os.Remove(markFile(tool, r.Rev))
			case live > 0:
				res.Held = append(res.Held, tool+"@"+shortRev(r.Rev)+" pinned")
				_ = os.Remove(markFile(tool, r.Rev))
			default:
				collected, freed, err := collect(tool, r.Rev, grace, now)
				if err != nil {
					return res, err
				}
				if collected {
					res.Deleted = append(res.Deleted, tool+"@"+shortRev(r.Rev))
					res.Freed += freed
				} else {
					res.Marked = append(res.Marked, tool+"@"+shortRev(r.Rev))
				}
			}
		}
	}
	return res, nil
}

// sweepRefs drops references whose worktree is gone and reports how many remain.
// Liveness is the worktree's existence, not the state directory's, which
// deliberately outlives it so a deleted environment never takes a database along.
func sweepRefs(tool, rev string) (live int, dropped []string, err error) {
	dir := refsDir(tool, rev)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil, nil
		}
		return 0, nil, err
	}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		body, err := os.ReadFile(path)
		if err != nil {
			return 0, nil, err
		}
		worktree := trimLine(string(body))
		if _, err := os.Stat(worktree); err == nil {
			live++
			continue
		}
		if err := os.Remove(path); err != nil {
			return 0, nil, err
		}
		dropped = append(dropped, worktree)
	}
	return live, dropped, nil
}

// collect deletes a revision if its unreferenced mark has aged past grace,
// otherwise it lays the mark down for the next pass.
func collect(tool, rev string, grace time.Duration, now time.Time) (bool, int64, error) {
	marked := readMark(tool, rev)
	if marked.IsZero() {
		return false, 0, os.WriteFile(markFile(tool, rev), []byte(now.UTC().Format(time.RFC3339)+"\n"), 0o644)
	}
	if now.Sub(marked) < grace {
		return false, 0, nil
	}
	size := dirSize(RevDir(tool, rev))
	if err := os.RemoveAll(RevDir(tool, rev)); err != nil {
		return false, 0, err
	}
	return true, size, nil
}

func dirSize(root string) int64 {
	var total int64
	_ = filepath.Walk(root, func(_ string, info os.FileInfo, err error) error {
		if err == nil && info != nil && !info.IsDir() {
			total += info.Size()
		}
		return nil
	})
	return total
}

func trimLine(s string) string {
	for len(s) > 0 && (s[len(s)-1] == '\n' || s[len(s)-1] == '\r' || s[len(s)-1] == ' ') {
		s = s[:len(s)-1]
	}
	return s
}
