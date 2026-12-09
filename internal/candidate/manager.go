package candidate

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
)

// SnapshotManager retains the selected executable under its verified content identity.
// Long-lived supervisors use it so an installed-binary update cannot replace their image.
func (s Store) SnapshotManager() (string, string, error) {
	return s.snapshotManager()
}

func (s Store) snapshotManager() (string, string, error) {
	source := s.Manager
	current, err := os.Executable()
	if err == nil && runtime.GOOS == "linux" && filepath.Clean(current) == filepath.Clean(source) {
		source = "/proc/self/exe"
	}
	image, err := os.Open(source)
	if err != nil {
		return "", "", fmt.Errorf("open candidate manager: %w", err)
	}
	defer image.Close()
	before, err := image.Stat()
	if err != nil {
		return "", "", err
	}
	if !before.Mode().IsRegular() || before.Mode().Perm()&0o111 == 0 {
		return "", "", fmt.Errorf("candidate manager must be a regular executable")
	}
	root := filepath.Join(s.Root, ".managers")
	if err = noSymlinkPath(root); err != nil {
		return "", "", err
	}
	if err = os.MkdirAll(root, 0o700); err != nil {
		return "", "", err
	}
	staged, err := os.CreateTemp(root, ".image-")
	if err != nil {
		return "", "", err
	}
	defer func() { _ = os.Remove(staged.Name()) }()
	hash := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(staged, hash), image)
	if copyErr == nil {
		copyErr = staged.Chmod(0o700)
	}
	if copyErr == nil {
		copyErr = staged.Sync()
	}
	closeErr := staged.Close()
	if copyErr != nil {
		return "", "", copyErr
	}
	if closeErr != nil {
		return "", "", closeErr
	}
	digest := hex.EncodeToString(hash.Sum(nil))
	if _, err = image.Seek(0, io.SeekStart); err != nil {
		return "", "", err
	}
	hash.Reset()
	if _, err = io.Copy(hash, image); err != nil {
		return "", "", err
	}
	after, err := image.Stat()
	if err != nil {
		return "", "", err
	}
	if before.Size() != after.Size() || before.Mode() != after.Mode() || !before.ModTime().Equal(after.ModTime()) || digest != hex.EncodeToString(hash.Sum(nil)) {
		return "", "", fmt.Errorf("manager executable changed while being copied; retry installation")
	}
	dir := filepath.Join(root, digest)
	if err = noSymlinkPath(dir); err != nil {
		return "", "", err
	}
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return "", "", err
	}
	path := filepath.Join(dir, "xwing")
	if err = os.Link(staged.Name(), path); err != nil && !os.IsExist(err) {
		return "", "", err
	}
	if err = verifyManager(path, digest); err != nil {
		return "", "", err
	}
	return path, digest, nil
}

func verifyManager(path, digest string) error {
	if err := noSymlinkPath(path); err != nil {
		return err
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o100 == 0 {
		return fmt.Errorf("stored manager is not a private executable")
	}
	hash := sha256.New()
	if _, err = io.Copy(hash, file); err != nil {
		return err
	}
	if hex.EncodeToString(hash.Sum(nil)) != digest {
		return fmt.Errorf("stored manager bytes differ from its content identity: %s", path)
	}
	return nil
}
