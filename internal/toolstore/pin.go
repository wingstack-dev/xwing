package toolstore

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ManifestName is the portable half of a pin: plain data that can travel to a
// runner that materializes its own shims.
const ManifestName = "pins.json"

// BinDirName is the shim directory a pinned environment puts ahead of the global
// bin directory on PATH.
const BinDirName = "bin"

// Manifest is what a worktree pinned. Tools maps a tool name to the revision this
// environment resolves for its whole life.
type Manifest struct {
	Version   int               `json:"version"`
	Worktree  string            `json:"worktree"`
	Store     string            `json:"store"`
	Bin       string            `json:"bin"`
	CreatedAt time.Time         `json:"created_at"`
	Tools     map[string]string `json:"tools"`
}

// Pin records the store's current revision of every tool for a worktree and
// materializes a shim directory resolving exactly those revisions. The revisions
// come from each tool's `current` pointer and nowhere else, so an environment
// whose bitwing was its own broken build can still report on it. stateDir is
// outside the checkout, so pinning never dirties the worktree.
func Pin(worktree, stateDir string) (Manifest, error) {
	tools, err := Tools()
	if err != nil {
		return Manifest{}, err
	}
	m := Manifest{
		Version:   1,
		Worktree:  worktree,
		Store:     Root(),
		Bin:       filepath.Join(stateDir, BinDirName),
		CreatedAt: time.Now().UTC(),
		Tools:     map[string]string{},
	}
	for _, tool := range tools {
		rev, err := Current(tool)
		if err != nil {
			return Manifest{}, err
		}
		if rev == "" {
			continue
		}
		if _, err := Resolve(tool, rev); err != nil {
			return Manifest{}, err
		}
		m.Tools[tool] = rev
	}
	if err := Apply(m); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

// Apply writes a manifest's shims, its store reference, and the manifest file. It
// is separate from Pin so a manifest carried in from elsewhere materializes
// through the same code path and fails the same way when a revision is missing.
func Apply(m Manifest) error {
	stateDir := filepath.Dir(m.Bin)
	// safety: a manifest that arrived from another machine is recorded against the store that
	// actually satisfied it, not the one that wrote it.
	m.Store = Root()
	if err := os.MkdirAll(m.Bin, 0o755); err != nil {
		return err
	}
	names := make([]string, 0, len(m.Tools))
	for tool := range m.Tools {
		names = append(names, tool)
	}
	sort.Strings(names)
	for _, tool := range names {
		rev := m.Tools[tool]
		if _, err := Resolve(tool, rev); err != nil {
			return err
		}
		if err := writeShim(filepath.Join(m.Bin, tool), tool, rev); err != nil {
			return err
		}
		if err := addRef(tool, rev, m.Worktree); err != nil {
			return err
		}
	}
	body, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(stateDir, ManifestName), append(body, '\n'), 0o644)
}

// Load reads the manifest an environment's state directory holds. No manifest
// means unpinned, reported as ok=false.
func Load(stateDir string) (m Manifest, ok bool, err error) {
	body, err := os.ReadFile(filepath.Join(stateDir, ManifestName))
	if err != nil {
		if os.IsNotExist(err) {
			return Manifest{}, false, nil
		}
		return Manifest{}, false, err
	}
	if err := json.Unmarshal(body, &m); err != nil {
		return Manifest{}, false, fmt.Errorf("%s is not a readable pin manifest: %w", filepath.Join(stateDir, ManifestName), err)
	}
	return m, true, nil
}

// Verify returns the tools whose revision is no longer in the store, sorted. An
// empty result means the pin is intact.
func Verify(m Manifest) []string {
	var missing []string
	for tool, rev := range m.Tools {
		if _, err := Resolve(tool, rev); err != nil {
			missing = append(missing, tool+"@"+shortRev(rev))
		}
	}
	sort.Strings(missing)
	return missing
}

// addRef puts the reference in the store beside the revision, so the collector
// answers "is anything using this?" without searching every worktree on the
// machine -- a search it could never prove complete.
func addRef(tool, rev, worktree string) error {
	dir := refsDir(tool, rev)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, refID(worktree)), []byte(worktree+"\n"), 0o644); err != nil {
		return err
	}
	// safety: a revision someone just pinned is no longer a collection candidate, even if a
	// sweep marked it a moment ago.
	return clearMark(tool, rev)
}

// clearMark removes a revision's unreferenced mark. An absent mark is normal.
func clearMark(tool, rev string) error {
	if err := os.Remove(markFile(tool, rev)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// Unpin drops every reference a worktree holds. GC also drops references whose
// worktree is gone, so this is the fast path rather than the only one.
func Unpin(worktree string) (int, error) {
	tools, err := Tools()
	if err != nil {
		return 0, err
	}
	dropped := 0
	for _, tool := range tools {
		revs, err := Revisions(tool)
		if err != nil {
			return dropped, err
		}
		for _, r := range revs {
			path := filepath.Join(refsDir(tool, r.Rev), refID(worktree))
			if err := os.Remove(path); err == nil {
				dropped++
			} else if !os.IsNotExist(err) {
				return dropped, err
			}
		}
	}
	return dropped, nil
}

// shimTemplate execs the pinned revision and refuses when it is missing. Falling
// back to the current build would be exactly the substitution the pin prevents,
// and a stderr warning is no defense. Exit 78 (EX_CONFIG) distinguishes a broken
// pin from the tool's own failures.
const shimTemplate = `#!/bin/sh
# Generated by xwing. This environment is pinned to one revision of %[1]s.
target=%[2]q
if [ ! -x "$target" ]; then
  echo "%[1]s: pinned revision %[3]s is missing from the tool store" >&2
  echo "  expected: $target" >&2
  echo "  refusing rather than running a different build: the pin is what keeps this" >&2
  echo "  environment on one revision, so falling back would be the swap it prevents." >&2
  echo "  repair:  xwing tool install --repo %[1]s   # rebuild the revision, then re-pin" >&2
  echo "  bypass:  run another build by its absolute path, deliberately" >&2
  exit 78
fi
exec "$target" "$@"
`

func writeShim(path, tool, rev string) error {
	body := fmt.Sprintf(shimTemplate, tool, BinPath(tool, rev), shortRev(rev))
	// safety: replaced rather than edited: the shim names one revision, so an existing one
	// from a previous pin must not survive as a stale line.
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return os.WriteFile(path, []byte(body), 0o755)
}

// ShimRevision reports the revision a shim resolves, read from the file, so a
// caller can check what an environment runs without trusting its manifest.
func ShimRevision(shim string) (tool, rev string, err error) {
	body, err := os.ReadFile(shim)
	if err != nil {
		return "", "", err
	}
	for _, line := range strings.Split(string(body), "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "target=")
		if !ok {
			continue
		}
		target := strings.Trim(rest, `"`)
		return filepath.Base(target), filepath.Base(filepath.Dir(target)), nil
	}
	return "", "", fmt.Errorf("%s is not an xwing shim", shim)
}
