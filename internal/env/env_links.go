package env

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	// EnvEvidenceLinkName is the symlink inside an environment root pointing to
	// its longer-lived evidence directory under ~/.xwing/evidence/envs/<id>.
	EnvEvidenceLinkName = ".evidence"
)

func resolveSymlinkTarget(root, linkTarget string) string {
	if filepath.IsAbs(linkTarget) {
		return filepath.Clean(linkTarget)
	}
	return filepath.Clean(filepath.Join(root, linkTarget))
}

// canonicalNearest resolves symlinks on path or, when path does not exist yet,
// on its deepest existing ancestor joined with the remaining relative tail.
func canonicalNearest(path string) (string, error) {
	clean := filepath.Clean(path)
	var tail []string
	cur := clean
	for {
		real, err := filepath.EvalSymlinks(cur)
		if err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				real = filepath.Join(real, tail[i])
			}
			return filepath.Clean(real), nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return clean, nil
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

// expectedManagedCanonical returns want anchored at canonical Home() without
// resolving symlinks inside Home(), so a symlink swapped on ~/.xwing/evidence
// or ~/.xwing/scratch cannot masquerade as the managed target.
func expectedManagedCanonical(want string) (string, bool) {
	cleanHome := filepath.Clean(Home())
	cleanWant := filepath.Clean(want)
	rel, err := filepath.Rel(cleanHome, cleanWant)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	realHome, err := canonicalNearest(cleanHome)
	if err != nil {
		return "", false
	}
	return filepath.Clean(filepath.Join(realHome, rel)), true
}

// matchesAllowedTarget requires the resolved symlink target to match an allowed
// managed path after full filesystem symlink resolution, anchored at canonical
// Home() so intermediate symlinks inside Home() cannot redirect the target.
func matchesAllowedTarget(resolved string, targets ...string) bool {
	realResolved, err := canonicalNearest(resolved)
	if err != nil {
		return false
	}
	for _, want := range targets {
		if want == "" {
			continue
		}
		realWant, ok := expectedManagedCanonical(want)
		if !ok {
			continue
		}
		if realResolved == realWant {
			return true
		}
	}
	return false
}

// mkdirContained creates base/segments... one component at a time after
// checking that every existing directory along base and its descendants is a
// plain directory (never a symlink). Nothing is created through a symlink.
func mkdirContained(root string, segments []string, perm os.FileMode) (string, error) {
	if err := ensurePlainDirTree(Home(), root, perm); err != nil {
		return "", err
	}
	current := filepath.Clean(root)
	for _, seg := range segments {
		next := filepath.Join(current, seg)
		info, err := os.Lstat(next)
		if os.IsNotExist(err) {
			if err := os.Mkdir(next, perm); err != nil && !os.IsExist(err) {
				return "", err
			}
			if err := ensurePlainDir(next); err != nil {
				return "", fmt.Errorf("path %s: %w", next, err)
			}
		} else if err != nil {
			return "", err
		} else if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("path %s traverses a symlink", next)
		} else if !info.IsDir() {
			return "", fmt.Errorf("path %s is not a directory", next)
		}
		current = next
	}
	return current, nil
}

// ensurePlainDirTree creates missing directories from anchor down to target,
// refusing any existing symlink or non-directory component below anchor.
func ensurePlainDirTree(anchor, target string, perm os.FileMode) error {
	cleanAnchor := filepath.Clean(anchor)
	cleanTarget := filepath.Clean(target)
	if err := os.MkdirAll(cleanAnchor, 0o755); err != nil {
		return err
	}
	if cleanTarget == cleanAnchor {
		return ensurePlainDir(cleanTarget)
	}
	rel, err := filepath.Rel(cleanAnchor, cleanTarget)
	if err != nil || rel == ".." || filepath.IsAbs(rel) {
		return fmt.Errorf("path %s is outside %s", cleanTarget, cleanAnchor)
	}
	current := cleanAnchor
	for _, seg := range splitRelPath(rel) {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return fmt.Errorf("path %s escapes %s", cleanTarget, cleanAnchor)
		}
		next := filepath.Join(current, seg)
		info, err := os.Lstat(next)
		if os.IsNotExist(err) {
			if err := os.Mkdir(next, perm); err != nil && !os.IsExist(err) {
				return err
			}
			if err := ensurePlainDir(next); err != nil {
				return fmt.Errorf("path %s: %w", next, err)
			}
		} else if err != nil {
			return err
		} else if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("path %s traverses a symlink", next)
		} else if !info.IsDir() {
			return fmt.Errorf("path %s is not a directory", next)
		}
		current = next
	}
	return nil
}

// isPlainDirPath reports whether target exists under anchor and every path
// component below anchor is a plain directory (never a symlink).
func isPlainDirPath(anchor, target string) bool {
	cleanAnchor := filepath.Clean(anchor)
	cleanTarget := filepath.Clean(target)
	rel, err := filepath.Rel(cleanAnchor, cleanTarget)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	if rel == "." {
		info, err := os.Lstat(cleanAnchor)
		return err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0
	}
	current := cleanAnchor
	for _, seg := range splitRelPath(rel) {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return false
		}
		current = filepath.Join(current, seg)
		info, err := os.Lstat(current)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return false
		}
	}
	return true
}

// validatePlainExistingPath verifies that every existing component from anchor
// down to target is a plain directory, without creating any directories.
func validatePlainExistingPath(anchor, target string) error {
	cleanAnchor := filepath.Clean(anchor)
	cleanTarget := filepath.Clean(target)
	rel, err := filepath.Rel(cleanAnchor, cleanTarget)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("path %s is outside %s", cleanTarget, cleanAnchor)
	}
	if rel == "." {
		return nil
	}
	current := cleanAnchor
	for _, seg := range splitRelPath(rel) {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return fmt.Errorf("path %s escapes %s", cleanTarget, cleanAnchor)
		}
		current = filepath.Join(current, seg)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("path %s traverses a symlink", current)
		}
		if !info.IsDir() {
			return fmt.Errorf("path %s is not a directory", current)
		}
	}
	return nil
}

func splitRelPath(rel string) []string {
	var parts []string
	for cur := filepath.Clean(rel); cur != "." && cur != string(filepath.Separator); {
		parts = append(parts, filepath.Base(cur))
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	return parts
}

// ensureEnvSymlink creates or validates a managed symlink inside root, refusing
// to replace a real file/directory or a symlink pointing elsewhere.
func ensureEnvSymlink(root, linkName, target string) error {
	link := filepath.Join(root, linkName)
	rel, err := filepath.Rel(root, target)
	if err != nil {
		rel = target
	}
	info, err := os.Lstat(link)
	if os.IsNotExist(err) {
		return os.Symlink(rel, link)
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return fmt.Errorf("environment link %s must be a symlink to %s", link, target)
	}
	cur, err := os.Readlink(link)
	if err != nil {
		return err
	}
	resolved := resolveSymlinkTarget(root, cur)
	if matchesAllowedTarget(resolved, target) {
		return nil
	}
	return fmt.Errorf("environment link %s points to %s, outside managed target %s", link, resolved, target)
}

// verifyEnvSymlink checks whether linkName inside root is absent or a managed
// symlink pointing to wantTarget. A real file, directory, or foreign symlink
// returns an error so lifecycle actions fail closed.
func verifyEnvSymlink(root, linkName, wantTarget string) (bool, error) {
	link := filepath.Join(root, linkName)
	info, err := os.Lstat(link)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return true, fmt.Errorf("environment link %s must be a symlink to %s", link, wantTarget)
	}
	cur, err := os.Readlink(link)
	if err != nil {
		return true, err
	}
	resolved := resolveSymlinkTarget(root, cur)
	if !matchesAllowedTarget(resolved, wantTarget) {
		return true, fmt.Errorf("environment link %s points outside managed target %s", link, wantTarget)
	}
	return true, nil
}

// removeManagedEnvSymlink unlinks linkName inside root only after proving it is
// a managed symlink. It never follows the symlink or removes its target.
func removeManagedEnvSymlink(root, linkName, wantTarget string) error {
	exists, err := verifyEnvSymlink(root, linkName, wantTarget)
	if err != nil || !exists {
		return err
	}
	if err := os.Remove(filepath.Join(root, linkName)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
