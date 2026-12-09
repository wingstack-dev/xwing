package projectenv

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

type File struct {
	Kind   string `json:"kind"`
	Path   string `json:"path"`
	Target string `json:"target,omitempty"`
	Status string `json:"status"`
}

func (p Project) Files() ([]File, error) {
	entries, err := os.ReadDir(p.Dir)
	if os.IsNotExist(err) {
		return []File{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []File{}
	for _, e := range entries {
		if !e.Type().IsRegular() || !isCentralEnvFile(e.Name()) {
			continue
		}
		target := filepath.Join(p.Dir, e.Name())
		dest := filepath.Join(p.Path, e.Name())
		row := File{Kind: "file", Path: dest, Target: target, Status: "missing"}
		fi, err := os.Lstat(dest)
		if err == nil {
			if fi.Mode()&os.ModeSymlink != 0 {
				actual, e := os.Readlink(dest)
				if e != nil {
					return nil, e
				}
				if !filepath.IsAbs(actual) {
					actual = filepath.Join(p.Path, actual)
				}
				if filepath.Clean(actual) == target {
					row.Status = "linked"
				} else {
					row.Status = "stale"
				}
			} else {
				row.Status = "regular"
			}
		} else if !os.IsNotExist(err) {
			return nil, err
		}
		out = append(out, row)
	}
	return out, nil
}

func (p Project) Link(dry bool) ([]File, error) {
	files, err := p.Files()
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		if f.Status == "regular" {
			return nil, fmt.Errorf("%s is a regular file; adopt it explicitly or move it, never overwritten", f.Path)
		}
	}
	for i, f := range files {
		if f.Status == "linked" {
			continue
		}
		if !dry {
			if f.Status == "stale" {
				if err = os.Remove(f.Path); err != nil {
					return nil, err
				}
			}
			if err = os.Symlink(f.Target, f.Path); err != nil {
				return nil, err
			}
		}
		files[i].Status = "link"
	}
	return files, nil
}

func (p Project) Init(dry, force bool) ([]File, error) {
	if _, err := ManifestPresent(p.Path); err != nil {
		return nil, err
	}
	var encoded bytes.Buffer
	encoder := yaml.NewEncoder(&encoded)
	encoder.SetIndent(2)
	if err := encoder.Encode(p.Manifest); err != nil {
		return nil, err
	}
	if err := encoder.Close(); err != nil {
		return nil, err
	}
	manifest := encoded.Bytes()

	type pending struct {
		path string
		data []byte
		mode os.FileMode
	}
	writes := []pending{}
	for _, item := range []pending{{filepath.Join(p.Path, ManifestName), manifest, 0o644}, {filepath.Join(p.Path, envLoadName), []byte(Loader), 0o644}} {
		data, e := os.ReadFile(item.path)
		if e == nil {
			if item.path == filepath.Join(p.Path, ManifestName) || string(data) == string(item.data) {
				continue
			}
			if !force {
				return nil, fmt.Errorf("%s has an existing loader; review migration then use --force", item.path)
			}
		} else if !os.IsNotExist(e) {
			return nil, e
		}
		fi, e := os.Lstat(item.path)
		if e == nil && !fi.Mode().IsRegular() {
			return nil, fmt.Errorf("%s is not a regular file", item.path)
		}
		writes = append(writes, item)
	}
	names := []string{".env-local"}
	for _, profile := range p.Manifest.Profiles {
		names = append(names, ".env-"+profile+"-overrides")
	}
	for _, name := range names {
		path := filepath.Join(p.Dir, name)
		fi, e := os.Lstat(path)
		if e == nil {
			if !fi.Mode().IsRegular() {
				return nil, fmt.Errorf("central profile %s is not a regular file", path)
			}
			continue
		}
		if !os.IsNotExist(e) {
			return nil, e
		}
		writes = append(writes, pending{path, nil, secretFileMode})
	}
	// safety: machine-local profile links must not enter Git with the shared loader.
	ignorePath := filepath.Join(p.Path, ".gitignore")
	if fi, e := os.Lstat(ignorePath); e == nil && !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", ignorePath)
	}
	ignore, err := os.ReadFile(ignorePath)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if !strings.Contains("\n"+string(ignore)+"\n", "\n.env-*\n!.env-load\n") {
		data := append([]byte(nil), ignore...)
		if len(data) > 0 && data[len(data)-1] != '\n' {
			data = append(data, '\n')
		}
		data = append(data, []byte("\n# Project profile links are machine-local.\n.env-*\n!.env-load\n")...)
		writes = append(writes, pending{ignorePath, data, 0o644})
	}
	existing, err := p.Files()
	if err != nil {
		return nil, err
	}
	for _, f := range existing {
		if f.Status == "regular" {
			return nil, fmt.Errorf("%s exists; adopt it before init", f.Path)
		}
	}
	// safety: conflicts must leave central state unchanged.
	for _, name := range names {
		fi, e := os.Lstat(filepath.Join(p.Path, name))
		if e == nil && fi.Mode()&os.ModeSymlink == 0 {
			return nil, fmt.Errorf("%s exists; use config env adopt before init", filepath.Join(p.Path, name))
		}
		if e != nil && !os.IsNotExist(e) {
			return nil, e
		}
	}
	out := []File{}
	for _, w := range writes {
		out = append(out, File{Kind: "file", Path: w.path, Status: "write"})
		if dry {
			continue
		}
		if err = os.MkdirAll(filepath.Dir(w.path), 0o755); err != nil {
			return nil, err
		}
		if w.mode == secretFileMode {
			f, e := os.OpenFile(w.path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, w.mode)
			if os.IsExist(e) {
				continue
			}
			if e != nil {
				return nil, e
			}
			if e = f.Close(); e != nil {
				return nil, e
			}
		} else if err = os.WriteFile(w.path, w.data, w.mode); err != nil {
			return nil, err
		}
	}
	links, err := p.Link(dry)
	return append(out, links...), err
}

func (p Project) Adopt(file string, dry bool) (File, error) {
	if file == "" {
		return File{}, fmt.Errorf("--file is required")
	}
	if !filepath.IsAbs(file) {
		file = filepath.Join(p.Path, file)
	}
	name := filepath.Base(file)
	if !isCentralEnvFile(name) {
		return File{}, fmt.Errorf("adopt requires an .env-* profile, not a loader")
	}
	fi, err := os.Lstat(file)
	if err != nil {
		return File{}, err
	}
	if !fi.Mode().IsRegular() {
		return File{}, fmt.Errorf("%s is not a regular file", file)
	}
	central := filepath.Join(p.Dir, name)
	if _, err = os.Lstat(central); err == nil {
		return File{}, fmt.Errorf("central file %s already exists", central)
	} else if !os.IsNotExist(err) {
		return File{}, err
	}
	result := File{Kind: "file", Path: file, Target: central, Status: "adopt"}
	if dry {
		return result, nil
	}
	if err = os.MkdirAll(p.Dir, 0o755); err != nil {
		return File{}, err
	}
	// safety: copying first supports separate mounts and preserves the source on failure.
	data, err := os.ReadFile(file)
	if err != nil {
		return File{}, err
	}
	f, err := os.OpenFile(central, os.O_WRONLY|os.O_CREATE|os.O_EXCL, secretFileMode)
	if err != nil {
		return File{}, err
	}
	_, writeErr := f.Write(data)
	closeErr := f.Close()
	if writeErr != nil {
		return File{}, writeErr
	}
	if closeErr != nil {
		return File{}, closeErr
	}
	if err = os.Remove(file); err != nil {
		return File{}, err
	}
	if err = os.Symlink(central, file); err != nil {
		return File{}, err
	}
	return result, nil
}

func Profiles(m Manifest) []string {
	out := append([]string(nil), m.Profiles...)
	sort.Strings(out)
	return out
}

func (p Project) MissingFiles() []string {
	out := []string{}
	for _, name := range []string{".env-local", ".env-" + p.Profile + "-overrides"} {
		path := filepath.Join(p.Dir, name)
		if _, err := os.Stat(path); os.IsNotExist(err) {
			out = append(out, path)
		}
	}
	return out
}

func SplitProfiles(s string) []string {
	if s == "" {
		return nil
	}
	out := []string{}
	for _, v := range strings.Split(s, ",") {
		out = append(out, strings.TrimSpace(v))
	}
	return out
}
