package env

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ArchiveEvidenceMaxBytes is the per-archive byte cap enforced on
// environment-owned evidence when an environment is archived.
const ArchiveEvidenceMaxBytes int64 = 250 << 20

var archivePrunableBlobExtensions = map[string]bool{
	".mp4":      true,
	".mov":      true,
	".webm":     true,
	".mkv":      true,
	".avi":      true,
	".zip":      true,
	".tar":      true,
	".gz":       true,
	".tgz":      true,
	".zst":      true,
	".bz2":      true,
	".xz":       true,
	".dmg":      true,
	".pkg":      true,
	".ipa":      true,
	".apk":      true,
	".aab":      true,
	".appimage": true,
}

// EvidenceRoot returns the consolidated root directory for all evidence under Xwing home.
func EvidenceRoot() string { return filepath.Join(Home(), "evidence") }

// EnvEvidenceRoot returns the root directory for environment-owned evidence.
func EnvEvidenceRoot() string { return filepath.Join(EvidenceRoot(), "envs") }

// ProjectEvidenceRoot returns the root directory for cross-environment,
// release, benchmark, and Sparkwing project evidence.
func ProjectEvidenceRoot() string { return filepath.Join(EvidenceRoot(), "projects") }

// SessionEvidencePath returns the canonical environment-owned evidence directory for id.
func SessionEvidencePath(id string) string { return filepath.Join(EnvEvidenceRoot(), id) }

// ResolveSessionEvidencePath returns the canonical environment-owned evidence directory for id.
func ResolveSessionEvidencePath(id string) string { return SessionEvidencePath(id) }

// InspectSessionEvidencePath validates the managed evidence directory path for
// id without creating directories, refusing any symlinked parent component.
func InspectSessionEvidencePath(id string) (string, error) {
	if err := validEvidenceSessionID(id); err != nil {
		return "", err
	}
	dir := SessionEvidencePath(id)
	if err := validatePlainExistingPath(Home(), dir); err != nil {
		return "", err
	}
	return dir, nil
}

func validEvidenceSessionID(id string) error {
	if id == "" || id == "." || id == ".." || id == "envs" || id == "projects" || filepath.Base(id) != id || strings.ContainsAny(id, `/\`) {
		return fmt.Errorf("invalid environment identity %q", id)
	}
	return nil
}

func validEvidenceSegment(seg string) error {
	if seg == "" || seg == "." || seg == ".." || filepath.Base(seg) != seg || strings.ContainsAny(seg, `/\`) {
		return fmt.Errorf("invalid evidence path segment %q", seg)
	}
	for _, r := range seg {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("invalid evidence path segment %q", seg)
		}
	}
	return nil
}

// ProjectEvidencePath resolves ~/.xwing/evidence/projects/<project>[/<work>]
// after validating every segment against traversal and separator injection.
func ProjectEvidencePath(project, work string) (string, error) {
	if err := validEvidenceSegment(project); err != nil {
		return "", fmt.Errorf("invalid project name %q", project)
	}
	parts := []string{ProjectEvidenceRoot(), project}
	if work != "" {
		if strings.Contains(work, `\`) || strings.HasPrefix(work, "/") || strings.HasSuffix(work, "/") {
			return "", fmt.Errorf("invalid work path %q", work)
		}
		for _, seg := range strings.Split(work, "/") {
			if err := validEvidenceSegment(seg); err != nil {
				return "", fmt.Errorf("invalid work path %q", work)
			}
			parts = append(parts, seg)
		}
	}
	return filepath.Join(parts...), nil
}

// EnsureProjectEvidence creates and returns the project evidence directory
// under ~/.xwing/evidence/projects/<project>[/<work>], refusing symlink escapes
// before creating any child directory.
func EnsureProjectEvidence(project, work string) (string, error) {
	if _, err := ProjectEvidencePath(project, work); err != nil {
		return "", err
	}
	segments := []string{project}
	if work != "" {
		segments = append(segments, strings.Split(work, "/")...)
	}
	projectsRoot := ProjectEvidenceRoot()
	dir, err := mkdirContained(projectsRoot, segments, 0o755)
	if err != nil {
		return "", err
	}
	if err := deleteContained(projectsRoot, dir, false); err != nil {
		return "", err
	}
	return dir, nil
}

// EnsureSessionEvidence creates and returns the environment-owned evidence
// directory for id, refusing symlink escapes before creating any directory.
func EnsureSessionEvidence(id string) (string, error) {
	if err := validEvidenceSessionID(id); err != nil {
		return "", err
	}
	envsRoot := EnvEvidenceRoot()
	dir, err := mkdirContained(envsRoot, []string{id}, 0o755)
	if err != nil {
		return "", err
	}
	if err := deleteContained(envsRoot, dir, false); err != nil {
		return "", err
	}
	return dir, nil
}

// EnsureSessionEvidenceLink creates the session's evidence directory and
// ensures root/.evidence points to it.
func EnsureSessionEvidenceLink(root, id string) (string, error) {
	dir, err := EnsureSessionEvidence(id)
	if err != nil {
		return "", err
	}
	if err := ensureEnvSymlink(root, EnvEvidenceLinkName, dir); err != nil {
		return "", err
	}
	return dir, nil
}

func ensurePlainDir(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("traverses a symlink")
	}
	if !info.IsDir() {
		return fmt.Errorf("is not a directory")
	}
	return nil
}

func isArchivePrunableBlob(name string) bool {
	lower := strings.ToLower(name)
	for _, compound := range []string{".tar.gz", ".tar.zst", ".tar.bz2", ".tar.xz"} {
		if strings.HasSuffix(lower, compound) {
			return true
		}
	}
	return archivePrunableBlobExtensions[filepath.Ext(lower)]
}

// PruneArchivedEvidence enforces maxBytes on an archived environment's evidence
// directory by removing raw media and archive blobs oldest-first while keeping
// summaries and lightweight captures intact.
func PruneArchivedEvidence(id string, maxBytes int64) (int, int64, error) {
	if err := validEvidenceSessionID(id); err != nil {
		return 0, 0, err
	}
	if maxBytes <= 0 {
		return 0, 0, nil
	}
	return pruneEvidenceDir(EnvEvidenceRoot(), SessionEvidencePath(id), maxBytes)
}

func pruneEvidenceDir(parentRoot, dir string, maxBytes int64) (int, int64, error) {
	if _, err := os.Lstat(dir); os.IsNotExist(err) {
		return 0, 0, nil
	} else if err != nil {
		return 0, 0, err
	}
	if err := ensurePlainDir(EvidenceRoot()); err != nil {
		return 0, 0, fmt.Errorf("evidence root %s: %w", EvidenceRoot(), err)
	}
	if err := ensurePlainDir(parentRoot); err != nil {
		return 0, 0, fmt.Errorf("evidence root %s: %w", parentRoot, err)
	}
	if err := deleteContained(parentRoot, dir, false); err != nil {
		return 0, 0, err
	}
	type blob struct {
		path    string
		size    int64
		modTime time.Time
	}
	var total int64
	var blobs []blob
	var dirs []string
	var walkErrs []error
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if !os.IsNotExist(walkErr) {
				walkErrs = append(walkErrs, walkErr)
			}
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			if path != dir {
				dirs = append(dirs, path)
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			if !os.IsNotExist(err) {
				walkErrs = append(walkErrs, err)
			}
			return nil
		}
		total += info.Size()
		if isArchivePrunableBlob(entry.Name()) {
			blobs = append(blobs, blob{path: path, size: info.Size(), modTime: info.ModTime()})
		}
		return nil
	})
	if err != nil {
		return 0, 0, errors.Join(append(walkErrs, err)...)
	}
	if total <= maxBytes {
		return 0, 0, errors.Join(walkErrs...)
	}
	sort.Slice(blobs, func(i, j int) bool {
		if !blobs[i].modTime.Equal(blobs[j].modTime) {
			return blobs[i].modTime.Before(blobs[j].modTime)
		}
		return blobs[i].path < blobs[j].path
	})
	removedCount := 0
	var removedBytes int64
	var removeErrs []error
	for _, b := range blobs {
		if total <= maxBytes {
			break
		}
		if err := os.Remove(b.path); err != nil && !os.IsNotExist(err) {
			removeErrs = append(removeErrs, err)
			continue
		}
		total -= b.size
		removedCount++
		removedBytes += b.size
	}
	if removedCount > 0 {
		sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
		for _, sub := range dirs {
			_ = os.Remove(sub)
		}
	}
	return removedCount, removedBytes, errors.Join(append(walkErrs, removeErrs...)...)
}

func removeSessionEvidence(id string) error {
	if err := validEvidenceSessionID(id); err != nil {
		return err
	}
	return removeEvidenceDir(EnvEvidenceRoot(), SessionEvidencePath(id))
}

func removeEvidenceDir(parentRoot, dir string) error {
	if _, err := os.Lstat(dir); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	if err := ensurePlainDir(EvidenceRoot()); err != nil {
		return fmt.Errorf("evidence root %s: %w", EvidenceRoot(), err)
	}
	if err := ensurePlainDir(parentRoot); err != nil {
		return fmt.Errorf("evidence root %s: %w", parentRoot, err)
	}
	if err := deleteContained(parentRoot, dir, false); err != nil {
		return err
	}
	return os.RemoveAll(dir)
}
