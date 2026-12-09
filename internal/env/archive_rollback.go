package env

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

type relocatedArchiveWorktree struct {
	source string
	from   string
	to     string
}

func rollbackInPlaceArchive(root string, createdRefs []pinnedArchiveRef, relocated []relocatedArchiveWorktree, createdSnapshotDir bool, cause error) error {
	var failures []error
	for i := len(relocated) - 1; i >= 0; i-- {
		wt := relocated[i]
		if _, err := git(wt.source, "worktree", "move", wt.to, wt.from); err != nil {
			failures = append(failures, fmt.Errorf("restore worktree %s to %s: %w", wt.to, wt.from, err))
		}
	}
	for _, pinned := range createdRefs {
		if err := deleteArchiveRef(pinned.source, pinned.ref); err != nil {
			failures = append(failures, fmt.Errorf("remove archive ref %s: %w", pinned.ref, err))
		}
	}
	if createdSnapshotDir {
		if err := os.RemoveAll(filepath.Join(root, archiveSnapshotsDir)); err != nil {
			failures = append(failures, fmt.Errorf("remove partial archive snapshots: %w", err))
		}
	}
	if len(failures) == 0 {
		return cause
	}
	return errors.Join(append([]error{cause}, failures...)...)
}
