package env

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/wingstack-dev/xwing/internal/gitenv"
)

const (
	archiveSnapshotsDir    = ".snapshots"
	archiveSnapshotsMarker = ".xwing-snapshots"
)

type pinnedArchiveRef struct {
	source string
	ref    string
}

type archiveSnapshotManifest struct {
	Version         int    `json:"version"`
	Head            string `json:"head"`
	Dirty           bool   `json:"dirty"`
	StagedSHA256    string `json:"staged_sha256,omitempty"`
	UnstagedSHA256  string `json:"unstaged_sha256,omitempty"`
	UntrackedSHA256 string `json:"untracked_sha256,omitempty"`
}

func gitRaw(dir string, args ...string) ([]byte, error) {
	command := gitenv.CommandContext(gitContext(), dir, args...)
	command.WaitDelay = gitWaitDelay
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return stdout.Bytes(), nil
}

func archiveSnapshotKey(repoPath string, isReference bool) string {
	slot := filepath.Base(filepath.Clean(repoPath))
	clean := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			return r
		}
		return '_'
	}, slot)
	if clean == "" || clean == "." || clean == ".." {
		clean = "repo"
	}
	if isReference {
		return "ref-" + clean
	}
	return "repo-" + clean
}

func hasOwnedArchiveSnapshots(s Session, root string) bool {
	if s.Status != "archived" || !s.HasOwnedSnapshots {
		return false
	}
	marker := filepath.Join(root, archiveSnapshotsDir, archiveSnapshotsMarker)
	info, err := os.Lstat(marker)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	return deleteContained(root, marker, false) == nil
}

func checkWorktreeArchivable(repo RepositoryState) error {
	if _, err := os.Lstat(repo.Path); err != nil {
		return fmt.Errorf("archive %s: %w", repo.Name, err)
	}
	if orphanedCheckout(repo.Path) {
		return nil
	}
	gitDir, err := git(repo.Path, "rev-parse", "--path-format=absolute", "--git-dir")
	if err != nil {
		return fmt.Errorf("archive %s: %w", repo.Name, err)
	}
	if _, err := os.Stat(filepath.Join(strings.TrimSpace(gitDir), "locked")); err == nil {
		return fmt.Errorf("archive %s: worktree is locked", repo.Name)
	}
	return nil
}

func canSnapshotWorktree(repo RepositoryState) ([]string, bool) {
	if orphanedCheckout(repo.Path) {
		return nil, false
	}
	source, err := mainCheckout(repo.Path)
	if err != nil || !samePath(source, repo.Source) || samePath(source, repo.Path) {
		return nil, false
	}
	if sub, err := git(repo.Path, "submodule", "status"); err != nil || strings.TrimSpace(sub) != "" {
		return nil, false
	}
	if hasInProgressGitOperation(repo.Path) {
		return nil, false
	}
	if unmerged, err := gitRaw(repo.Path, "ls-files", "-u", "-z"); err != nil || len(unmerged) > 0 {
		return nil, false
	}
	installs, skipped := rebuildableInstalls(repo)
	if len(skipped) > 0 {
		return nil, false
	}
	for _, modules := range installs {
		if installHasNestedRepo(modules) {
			return nil, false
		}
	}
	if !allUntrackedSerializable(repo.Path) {
		return nil, false
	}
	links, err := classifyIgnoredFiles(repo, true)
	if err != nil {
		return nil, false
	}
	sort.Strings(links)
	return links, true
}

func installHasNestedRepo(modules string) bool {
	found := false
	_ = filepath.WalkDir(modules, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			found = true
			return filepath.SkipAll
		}
		if entry.Name() == ".git" {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

func allUntrackedSerializable(repoPath string) bool {
	canonicalRoot, err := filepath.EvalSymlinks(repoPath)
	if err != nil {
		return false
	}
	raw, err := gitRaw(repoPath, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return false
	}
	for _, rel := range strings.Split(string(raw), "\x00") {
		if rel == "" {
			continue
		}
		if strings.HasSuffix(rel, "/") {
			return false
		}
		full := filepath.Join(repoPath, filepath.FromSlash(rel))
		info, err := os.Lstat(full)
		if err != nil {
			return false
		}
		if info.Mode()&os.ModeSymlink != 0 {
			resolved, err := filepath.EvalSymlinks(full)
			if err != nil || !pathInside(resolved, canonicalRoot) {
				return false
			}
			continue
		}
		if !info.Mode().IsRegular() {
			return false
		}
	}
	return true
}

func isSourceSymlink(repoPath, relative, canonicalSource string) bool {
	full := filepath.Join(repoPath, filepath.FromSlash(relative))
	info, err := os.Lstat(full)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return false
	}
	resolved, err := filepath.EvalSymlinks(full)
	if err != nil {
		return false
	}
	return pathInside(resolved, canonicalSource)
}

func hasInProgressGitOperation(repoPath string) bool {
	gitDir, err := git(repoPath, "rev-parse", "--path-format=absolute", "--git-dir")
	if err != nil {
		return true
	}
	gitDir = strings.TrimSpace(gitDir)
	for _, marker := range []string{
		"MERGE_HEAD",
		"REBASE_HEAD",
		"CHERRY_PICK_HEAD",
		"REVERT_HEAD",
		"BISECT_LOG",
		"rebase-merge",
		"rebase-apply",
		"sequencer",
	} {
		if _, err := os.Lstat(filepath.Join(gitDir, marker)); err == nil {
			return true
		}
	}
	return false
}

func snapshotDiffArgs(cached bool) []string {
	args := []string{
		"-c", "diff.noprefix=false",
		"-c", "color.ui=never",
		"-c", "diff.mnemonicPrefix=false",
		"-c", "core.quotePath=true",
		"diff",
	}
	if cached {
		args = append(args, "--cached")
	}
	return append(args, "--binary", "--no-ext-diff", "--no-textconv", "--no-color", "--full-index", "--src-prefix=a/", "--dst-prefix=b/")
}

func writeFingerprintHeader(h hash.Hash, headSHA, status string, staged, unstaged []byte) {
	fmt.Fprintf(h, "head:%s\nstatus:%s\nstaged:%s\nunstaged:%s\n", strings.TrimSpace(headSHA), status, sha256Hex(staged), sha256Hex(unstaged))
}

func reservesSnapshotsName(name string) bool {
	clean := filepath.Clean(name)
	head, _, _ := strings.Cut(clean, string(os.PathSeparator))
	return strings.EqualFold(head, archiveSnapshotsDir)
}

func readTrackedSnapshotState(repoPath string) (string, string, []byte, []byte, error) {
	headSHA, err := git(repoPath, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return "", "", nil, nil, err
	}
	status, err := git(repoPath, "--no-optional-locks", "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return "", "", nil, nil, err
	}
	staged, err := gitRaw(repoPath, snapshotDiffArgs(true)...)
	if err != nil {
		return "", "", nil, nil, err
	}
	unstaged, err := gitRaw(repoPath, snapshotDiffArgs(false)...)
	if err != nil {
		return "", "", nil, nil, err
	}
	return strings.TrimSpace(headSHA), status, staged, unstaged, nil
}

func snapshotContentFingerprint(repoPath string, sourceSymlinks []string) (string, error) {
	headSHA, status, staged, unstaged, err := readTrackedSnapshotState(repoPath)
	if err != nil {
		return "", err
	}
	untrackedRaw, err := gitRaw(repoPath, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return "", err
	}
	var untracked []string
	seen := map[string]bool{}
	for _, entry := range strings.Split(string(untrackedRaw), "\x00") {
		if entry != "" && !seen[entry] {
			seen[entry] = true
			untracked = append(untracked, entry)
		}
	}
	for _, link := range sourceSymlinks {
		if link != "" && !seen[link] {
			seen[link] = true
			untracked = append(untracked, link)
		}
	}
	sort.Strings(untracked)
	h := sha256.New()
	writeFingerprintHeader(h, headSHA, status, staged, unstaged)
	for _, rel := range untracked {
		full := filepath.Join(repoPath, filepath.FromSlash(rel))
		info, err := os.Lstat(full)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "entry:%q:%o\n", rel, info.Mode())
		if info.Mode()&os.ModeSymlink != 0 {
			target, err := os.Readlink(full)
			if err != nil {
				return "", err
			}
			fmt.Fprintf(h, "link:%q\n", target)
		} else if info.Mode().IsRegular() {
			sum, err := sha256File(full)
			if err != nil {
				return "", err
			}
			fmt.Fprintf(h, "file:%s\n", sum)
		} else {
			return "", fmt.Errorf("unsupported untracked entry %q", rel)
		}
	}
	if len(untracked) > 0 {
		headAfter, statusAfter, stagedAfter, unstagedAfter, err := readTrackedSnapshotState(repoPath)
		if err != nil {
			return "", err
		}
		if headAfter != headSHA || statusAfter != status || !bytes.Equal(stagedAfter, staged) || !bytes.Equal(unstagedAfter, unstaged) {
			return "", fmt.Errorf("worktree %s changed while fingerprinting snapshot", repoPath)
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func captureWorktreeSnapshot(sessionID, archiveRoot, key string, repo RepositoryState, isReference bool, sourceSymlinks []string, createdRefs *[]pinnedArchiveRef) (RepositoryState, string, bool, error) {
	baseline, err := snapshotContentFingerprint(repo.Path, sourceSymlinks)
	if err != nil {
		return repo, "", false, fmt.Errorf("fingerprint %s before archive: %w", repo.Name, err)
	}
	headSHA, err := git(repo.Path, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return repo, "", false, fmt.Errorf("archive snapshot %s HEAD: %w", repo.Name, err)
	}
	headSHA = strings.TrimSpace(headSHA)
	archiveRef := fmt.Sprintf("refs/xwing/archives/%s/%s", sessionID, key)
	if _, err := git(repo.Source, "update-ref", archiveRef, headSHA); err != nil {
		return repo, "", false, fmt.Errorf("pin archive ref for %s: %w", repo.Name, err)
	}
	*createdRefs = append(*createdRefs, pinnedArchiveRef{source: repo.Source, ref: archiveRef})
	branch, branchErr := git(repo.Path, "symbolic-ref", "--quiet", "--short", "HEAD")
	if branchErr == nil && !isReference && strings.TrimSpace(branch) != "" {
		repo.Branch = strings.TrimSpace(branch)
	} else {
		repo.Branch = ""
	}
	repo.HeadRevision = headSHA
	repo.ArchiveRef = archiveRef

	status, err := git(repo.Path, "--no-optional-locks", "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return repo, "", false, fmt.Errorf("inspect %s status for archive: %w", repo.Name, err)
	}
	dirty := strings.TrimSpace(status) != ""

	staged, err := gitRaw(repo.Path, snapshotDiffArgs(true)...)
	if err != nil {
		return repo, "", false, fmt.Errorf("capture staged diff for %s: %w", repo.Name, err)
	}
	unstaged, err := gitRaw(repo.Path, snapshotDiffArgs(false)...)
	if err != nil {
		return repo, "", false, fmt.Errorf("capture unstaged diff for %s: %w", repo.Name, err)
	}
	untrackedRaw, err := gitRaw(repo.Path, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return repo, "", false, fmt.Errorf("list untracked files for %s: %w", repo.Name, err)
	}
	var untracked []string
	seen := map[string]bool{}
	for _, entry := range strings.Split(string(untrackedRaw), "\x00") {
		if entry != "" && !seen[entry] {
			seen[entry] = true
			untracked = append(untracked, entry)
		}
	}
	for _, link := range sourceSymlinks {
		if link != "" && !seen[link] {
			seen[link] = true
			untracked = append(untracked, link)
		}
	}
	sort.Strings(untracked)

	capturedDigest := sha256.New()
	writeFingerprintHeader(capturedDigest, headSHA, status, staged, unstaged)
	createdSnapshotDir := false
	if len(staged) > 0 || len(unstaged) > 0 || len(untracked) > 0 {
		snapRoot := filepath.Join(archiveRoot, archiveSnapshotsDir)
		_, statBeforeErr := os.Lstat(snapRoot)
		existedBefore := statBeforeErr == nil
		snapDir := filepath.Join(snapRoot, key)
		if err := os.MkdirAll(snapDir, 0o755); err != nil {
			if !existedBefore {
				if _, statAfterErr := os.Lstat(snapRoot); statAfterErr == nil {
					createdSnapshotDir = true
				}
			}
			return repo, "", createdSnapshotDir, err
		}
		if !existedBefore {
			createdSnapshotDir = true
		}
		if err := os.WriteFile(filepath.Join(snapRoot, archiveSnapshotsMarker), []byte("xwing-snapshots-v1\n"), 0o600); err != nil {
			return repo, "", createdSnapshotDir, err
		}
		manifest := archiveSnapshotManifest{Version: 1, Head: headSHA, Dirty: dirty}
		if len(staged) > 0 {
			if err := os.WriteFile(filepath.Join(snapDir, "staged.patch"), staged, 0o600); err != nil {
				return repo, "", createdSnapshotDir, err
			}
			manifest.StagedSHA256 = sha256Hex(staged)
		}
		if len(unstaged) > 0 {
			if err := os.WriteFile(filepath.Join(snapDir, "unstaged.patch"), unstaged, 0o600); err != nil {
				return repo, "", createdSnapshotDir, err
			}
			manifest.UnstagedSHA256 = sha256Hex(unstaged)
		}
		if len(untracked) > 0 {
			tarPath := filepath.Join(snapDir, "untracked.tar.gz")
			sum, err := writeUntrackedTarGz(repo.Path, untracked, tarPath, capturedDigest)
			if err != nil {
				return repo, "", createdSnapshotDir, fmt.Errorf("archive untracked files for %s: %w", repo.Name, err)
			}
			manifest.UntrackedSHA256 = sum
		}
		encoded, err := json.Marshal(manifest)
		if err != nil {
			return repo, "", createdSnapshotDir, err
		}
		if err := os.WriteFile(filepath.Join(snapDir, "manifest.json"), encoded, 0o600); err != nil {
			return repo, "", createdSnapshotDir, err
		}
		repo.ArchiveSnapshotDir = key
	} else {
		repo.ArchiveSnapshotDir = ""
	}
	if hex.EncodeToString(capturedDigest.Sum(nil)) != baseline {
		return repo, "", createdSnapshotDir, fmt.Errorf("worktree %s changed during archive snapshot capture", repo.Name)
	}
	repo.ArchiveSnapshot = true
	repo.ArchiveDirty = dirty
	repo.Dirty = dirty
	if !pathInside(repo.Path, archiveRoot) {
		repo.Path = filepath.Join(archiveRoot, filepath.Base(repo.Path))
	}
	return repo, baseline, createdSnapshotDir, nil
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func writeUntrackedTarGz(repoPath string, relPaths []string, dest string, entryDigest hash.Hash) (string, error) {
	file, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}
	digest := sha256.New()
	gz := gzip.NewWriter(io.MultiWriter(file, digest))
	tw := tar.NewWriter(gz)
	cleanup := func(cause error) (string, error) {
		_ = tw.Close()
		_ = gz.Close()
		_ = file.Close()
		_ = os.Remove(dest)
		return "", cause
	}
	for _, rel := range relPaths {
		rawRel := rel
		rel = filepath.ToSlash(filepath.Clean(rel))
		if !filepath.IsLocal(filepath.FromSlash(rel)) {
			return cleanup(fmt.Errorf("unsafe untracked path %q", rel))
		}
		full := filepath.Join(repoPath, filepath.FromSlash(rel))
		info, err := os.Lstat(full)
		if err != nil {
			return cleanup(err)
		}
		var linkTarget string
		if info.Mode()&os.ModeSymlink != 0 {
			linkTarget, err = os.Readlink(full)
			if err != nil {
				return cleanup(err)
			}
		} else if !info.Mode().IsRegular() {
			return cleanup(fmt.Errorf("unsupported untracked entry %q (%s)", rel, info.Mode()))
		}
		hdr, err := tar.FileInfoHeader(info, linkTarget)
		if err != nil {
			return cleanup(err)
		}
		hdr.Name = rel
		if err := tw.WriteHeader(hdr); err != nil {
			return cleanup(err)
		}
		if entryDigest != nil {
			fmt.Fprintf(entryDigest, "entry:%q:%o\n", rawRel, info.Mode())
		}
		if info.Mode()&os.ModeSymlink != 0 {
			if entryDigest != nil {
				fmt.Fprintf(entryDigest, "link:%q\n", linkTarget)
			}
		} else if info.Mode().IsRegular() {
			src, err := os.Open(full)
			if err != nil {
				return cleanup(err)
			}
			fileHash := sha256.New()
			dst := io.Writer(tw)
			if entryDigest != nil {
				dst = io.MultiWriter(tw, fileHash)
			}
			_, copyErr := io.Copy(dst, src)
			closeErr := src.Close()
			if copyErr != nil {
				return cleanup(copyErr)
			}
			if closeErr != nil {
				return cleanup(closeErr)
			}
			if entryDigest != nil {
				fmt.Fprintf(entryDigest, "file:%s\n", hex.EncodeToString(fileHash.Sum(nil)))
			}
		}
	}
	if err := tw.Close(); err != nil {
		_ = gz.Close()
		_ = file.Close()
		return "", err
	}
	if err := gz.Close(); err != nil {
		_ = file.Close()
		return "", err
	}
	if err := file.Close(); err != nil {
		return "", err
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

func validateArchiveSnapshotPayloads(archiveRoot string, repo RepositoryState) (*archiveSnapshotManifest, error) {
	if !repo.ArchiveSnapshot || repo.ArchiveSnapshotDir == "" {
		return nil, nil
	}
	snapDir := filepath.Join(archiveRoot, archiveSnapshotsDir, repo.ArchiveSnapshotDir)
	raw, err := os.ReadFile(filepath.Join(snapDir, "manifest.json"))
	if err != nil {
		return nil, fmt.Errorf("read %s archive snapshot manifest: %w", repo.Name, err)
	}
	var manifest archiveSnapshotManifest
	if err := json.Unmarshal(raw, &manifest); err != nil || manifest.Version != 1 {
		return nil, fmt.Errorf("invalid %s archive snapshot manifest", repo.Name)
	}
	checks := []struct {
		name string
		want string
	}{
		{"staged.patch", manifest.StagedSHA256},
		{"unstaged.patch", manifest.UnstagedSHA256},
		{"untracked.tar.gz", manifest.UntrackedSHA256},
	}
	for _, check := range checks {
		if check.want == "" {
			continue
		}
		got, err := sha256File(filepath.Join(snapDir, check.name))
		if err != nil {
			return nil, fmt.Errorf("verify %s archive payload %s: %w", repo.Name, check.name, err)
		}
		if got != check.want {
			return nil, fmt.Errorf("corrupt %s archive payload %s: checksum mismatch", repo.Name, check.name)
		}
	}
	return &manifest, nil
}

func restoreWorktreeSnapshot(archiveRoot string, repo RepositoryState, newPath string) (string, error) {
	manifest, err := validateArchiveSnapshotPayloads(archiveRoot, repo)
	if err != nil {
		return repo.Branch, err
	}
	restoredBranch := repo.Branch
	targetRef := archiveSnapshotCommitRef(repo)
	if targetRef == "" {
		return "", fmt.Errorf("restore %s: missing archived commit reference", repo.Name)
	}
	checkoutBranch := false
	if repo.Branch != "" && repo.HeadRevision != "" {
		if tip, err := git(repo.Source, "rev-parse", "--verify", "refs/heads/"+repo.Branch); err == nil && strings.TrimSpace(tip) == repo.HeadRevision {
			checkoutBranch = true
		}
	}
	if checkoutBranch {
		if _, err := git(repo.Source, "worktree", "add", newPath, repo.Branch); err != nil {
			return "", fmt.Errorf("restore %s worktree: %w", repo.Name, err)
		}
	} else {
		restoredBranch = ""
		if _, err := git(repo.Source, "worktree", "add", "--detach", newPath, targetRef); err != nil {
			return "", fmt.Errorf("restore %s worktree at %s: %w", repo.Name, targetRef, err)
		}
	}
	if manifest == nil {
		return restoredBranch, nil
	}
	snapDir := filepath.Join(archiveRoot, archiveSnapshotsDir, repo.ArchiveSnapshotDir)
	if manifest.StagedSHA256 != "" {
		stagedPatch := filepath.Join(snapDir, "staged.patch")
		if _, err := git(newPath, "apply", "--index", "--binary", "--whitespace=nowarn", stagedPatch); err != nil {
			return restoredBranch, fmt.Errorf("restore %s staged changes: %w", repo.Name, err)
		}
	}
	if manifest.UnstagedSHA256 != "" {
		unstagedPatch := filepath.Join(snapDir, "unstaged.patch")
		if _, err := git(newPath, "apply", "--binary", "--whitespace=nowarn", unstagedPatch); err != nil {
			return restoredBranch, fmt.Errorf("restore %s unstaged changes: %w", repo.Name, err)
		}
	}
	if manifest.UntrackedSHA256 != "" {
		untrackedArchive := filepath.Join(snapDir, "untracked.tar.gz")
		if err := extractUntrackedTarGz(untrackedArchive, newPath); err != nil {
			return restoredBranch, fmt.Errorf("restore %s untracked files: %w", repo.Name, err)
		}
	}
	return restoredBranch, nil
}

func extractUntrackedTarGz(archivePath, destRoot string) error {
	canonicalDest, err := filepath.EvalSymlinks(destRoot)
	if err != nil {
		return err
	}
	file, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer file.Close()
	gz, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return gz.Close()
		}
		if err != nil {
			return err
		}
		rel := filepath.Clean(filepath.FromSlash(hdr.Name))
		if !filepath.IsLocal(rel) || rel == "." {
			return fmt.Errorf("unsafe archive entry %q", hdr.Name)
		}
		target := filepath.Join(canonicalDest, rel)
		if err := ensureNoSymlinkParent(canonicalDest, filepath.Dir(target)); err != nil {
			return fmt.Errorf("archive entry %q: %w", hdr.Name, err)
		}
		if _, err := os.Lstat(target); err == nil {
			return fmt.Errorf("archive entry %q collides with an existing file", hdr.Name)
		} else if !os.IsNotExist(err) {
			return err
		}
		switch hdr.Typeflag {
		case tar.TypeReg:
			mode := os.FileMode(hdr.Mode) & 0o777
			if mode == 0 {
				mode = 0o644
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_EXCL, mode)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(out, tr)
			closeErr := out.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
		case tar.TypeSymlink:
			if err := os.Symlink(hdr.Linkname, target); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unsupported archive entry %q (type %d)", hdr.Name, hdr.Typeflag)
		}
	}
}

func ensureNoSymlinkParent(root, dir string) error {
	if dir == root {
		return nil
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil || !filepath.IsLocal(rel) {
		return fmt.Errorf("path escapes worktree")
	}
	current := root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			if mkErr := os.Mkdir(current, 0o755); mkErr != nil {
				return mkErr
			}
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("parent %s is not a plain directory", current)
		}
	}
	return nil
}

func deleteArchiveRef(source, ref string) error {
	if source == "" || ref == "" || !strings.HasPrefix(ref, "refs/xwing/archives/") {
		return nil
	}
	if _, err := os.Stat(source); os.IsNotExist(err) {
		return nil
	}
	if _, err := git(source, "show-ref", "--verify", "--quiet", ref); err != nil {
		return nil
	}
	_, err := git(source, "update-ref", "-d", ref)
	return err
}

func archiveSnapshotCommitRef(repo RepositoryState) string {
	if repo.ArchiveRef != "" {
		return repo.ArchiveRef
	}
	if repo.Branch != "" {
		return "refs/heads/" + repo.Branch
	}
	return repo.HeadRevision
}

func orphanSnapshotState(archiveRoot string, repo RepositoryState, fingerprint bool) (string, string) {
	files, totalBytes := 0, int64(0)
	digest := sha256.New()
	fmt.Fprintf(digest, "snapshot %q %q %q %t\n", repo.Name, repo.Branch, repo.HeadRevision, repo.ArchiveDirty)
	var walkErr error
	if repo.ArchiveSnapshotDir != "" {
		snapDir := filepath.Join(archiveRoot, archiveSnapshotsDir, repo.ArchiveSnapshotDir)
		walkErr = filepath.WalkDir(snapDir, func(path string, entry os.DirEntry, err error) error {
			if err != nil {
				if os.IsNotExist(err) {
					return nil
				}
				return err
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(snapDir, path)
			fmt.Fprintf(digest, "%q %o %d %d\n", rel, info.Mode(), info.Size(), info.ModTime().UnixNano())
			if info.Mode().IsRegular() {
				files++
				totalBytes += info.Size()
				if fingerprint {
					f, err := os.Open(path)
					if err != nil {
						return err
					}
					_, copyErr := io.Copy(digest, f)
					f.Close()
					if copyErr != nil {
						return copyErr
					}
				}
			}
			return nil
		})
	}
	loss := fmt.Sprintf("%s's repository is gone (%s no longer exists), so its commits cannot be recovered and its %d snapshot files (%.1f MiB) in %s are the only remaining copy",
		repo.Name, repo.Source, files, float64(totalBytes)/(1<<20), archiveRoot)
	if walkErr != nil {
		return loss + fmt.Sprintf("; part of it cannot be read (%v), so gc cannot delete it", walkErr), ""
	}
	if !fingerprint {
		return loss, ""
	}
	return loss, hex.EncodeToString(digest.Sum(nil))
}
