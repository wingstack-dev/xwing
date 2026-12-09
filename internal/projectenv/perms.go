package projectenv

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// beyondOwner are the permission bits that grant a file to somebody other than
// its owner.
const beyondOwner = 0o077

// isCentralEnvFile reports whether a filename is a managed profile file.
func isCentralEnvFile(name string) bool {
	return name != envLoadName && strings.HasPrefix(name, envFilePrefix)
}

// PermIssue is one central env file whose mode grants access beyond its owner.
type PermIssue struct {
	// Path locates the file under ConfigRoot(). It is relative because the
	// finding's fingerprint is built from it, and an absolute path would make the
	// same exposed file a different finding under a different config root.
	Path string `json:"path"`
	// Mode is the permission bits found on disk, octal, e.g. "0644".
	Mode string `json:"mode"`
	// HoldsValues reports whether the file carries at least one assignment: a
	// populated file readable by others is a credential already exposed, an empty
	// placeholder is the same defect before anything is at stake.
	HoldsValues bool `json:"holds_values"`
}

// ConfigPerms is one complete walk of the central env files. Checked separates
// a clean result from a blind one: zero issues out of zero files inspected is
// not the same news as zero issues out of twenty-five.
type ConfigPerms struct {
	Root    string      `json:"root"`
	Checked int         `json:"checked"`
	Issues  []PermIssue `json:"issues"`
}

// AuditConfigPerms inspects every profile file under ConfigRoot() and reports
// the ones readable or writable beyond their owner. It reports only: repairing
// a file in passing would erase the exposure the report exists to make visible.
//
// A directory it cannot read fails the whole walk and returns nothing it did see, since a partial look reported
// as a complete one would clear findings about files it never opened. Symlinks
// are stepped over: a link's own mode is not meaningfully settable.
func AuditConfigPerms() (ConfigPerms, error) {
	root := ConfigRoot()
	res := ConfigPerms{Root: root, Issues: []PermIssue{}}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !isCentralEnvFile(d.Name()) {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if !fi.Mode().IsRegular() {
			return nil
		}
		res.Checked++
		perm := fi.Mode().Perm()
		if perm&beyondOwner == 0 {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		values, err := holdsValues(path)
		if err != nil {
			return err
		}
		res.Issues = append(res.Issues, PermIssue{
			Path:        rel,
			Mode:        fmt.Sprintf("%04o", perm),
			HoldsValues: values,
		})
		return nil
	})
	if err != nil {
		return ConfigPerms{Root: root, Issues: []PermIssue{}}, fmt.Errorf("walk %s: %w", root, err)
	}
	return res, nil
}

// holdsValues reports whether an env file carries at least one assignment. No
// value is kept or reported anywhere, because a check that leaks what it is
// guarding is its own exposure.
func holdsValues(path string) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return false, fmt.Errorf("read %s: %w", path, err)
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		return true, nil
	}
	return false, nil
}
