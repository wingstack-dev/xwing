package processowner

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func normalize(options Options) (Options, error) {
	if !filepath.IsAbs(options.Root) || filepath.Clean(options.Root) != options.Root || options.Root == string(filepath.Separator) {
		return options, errors.New("owner root must be a clean absolute directory")
	}
	if options.Scope == "" || len(options.Scope) > 1024 {
		return options, errors.New("owner scope must be nonempty and bounded")
	}
	if options.Grace == 0 {
		options.Grace = 5e9
	}
	if options.Force == 0 {
		options.Force = 5e9
	}
	if options.Grace < 0 || options.Force < 0 || options.Grace > 60e9 || options.Force > 60e9 {
		return options, errors.New("owner cleanup windows must be between zero and one minute")
	}
	return options, nil
}

func noSymlinks(path string) error {
	for current := path; current != "" && current != filepath.Dir(current); current = filepath.Dir(current) {
		info, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("owner path traverses a symlink: %s", current)
		}
	}
	return nil
}

func readRecord(options Options, ref Reference) (record, error) {
	var result record
	if !filepath.IsAbs(options.Root) || !filepath.IsAbs(ref.Path) || ref.Scope != options.Scope || filepath.Dir(ref.Path) != options.Root || filepath.Clean(ref.Path) != ref.Path {
		return result, errors.New("owner reference belongs to another scope or directory")
	}
	if err := noSymlinks(ref.Path); err != nil {
		return result, err
	}
	f, err := openRecord(ref.Path)
	if err != nil {
		return result, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return result, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || info.Size() > 64*1024 {
		return result, errors.New("owner record must be a private bounded regular file")
	}
	if err = json.NewDecoder(io.LimitReader(f, 64*1024+1)).Decode(&result); err != nil {
		return result, errors.New("owner record is invalid")
	}
	if result.Version != 1 || result.Scope != options.Scope || len(result.Token) != 64 || result.Status.OwnerPID <= 0 || len(result.ID) != 32 || filepath.Base(ref.Path) != result.ID+".json" {
		return result, errors.New("owner record identity is incomplete or unsupported")
	}
	return result, nil
}

func writeRecord(path string, value record) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".owner-state-*")
	if err != nil {
		return err
	}
	defer func() { cleanupError("remove temporary owner record", os.Remove(f.Name())) }()
	if _, err = f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// Cleanup stops acknowledged owners in a scope; missing or corrupt ownership is a refusal.
func Cleanup(options Options) error {
	var err error
	options, err = normalize(options)
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(options.Root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		ref := Reference{Path: filepath.Join(options.Root, entry.Name()), Scope: options.Scope}
		f, e := openRecord(ref.Path)
		if e != nil {
			return e
		}
		info, e := f.Stat()
		if e != nil || !info.Mode().IsRegular() || info.Size() > 64*1024 {
			f.Close()
			return errors.New("unsafe owner record prevents cleanup")
		}
		var header struct {
			Scope string `json:"scope"`
		}
		e = json.NewDecoder(io.LimitReader(f, 64*1024+1)).Decode(&header)
		f.Close()
		if e != nil {
			return errors.New("invalid owner record prevents cleanup")
		}

		if header.Scope != options.Scope {
			continue
		}
		if e = stopWithBudget(options, ref); e != nil {
			return e
		}
	}
	return nil
}
