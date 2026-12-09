package toolruntime

import (
	"encoding/json"
	"errors"
	"io"
	"os"
)

func readRuntimeJSON(path string, value any, limit int64) (bool, error) {
	if err := noSymlink(path); err != nil {
		return false, err
	}
	before, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !before.Mode().IsRegular() || before.Mode().Perm()&0o077 != 0 || before.Size() > limit {
		return false, errors.New("runtime ownership must be a private bounded regular file")
	}
	f, err := openServiceArtifact(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	after, err := f.Stat()
	if err != nil {
		return false, err
	}
	if !os.SameFile(before, after) {
		return false, errors.New("runtime ownership changed during inspection")
	}
	decoder := json.NewDecoder(io.LimitReader(f, limit+1))
	if err = decoder.Decode(value); err != nil {
		return false, errors.New("runtime ownership metadata is malformed")
	}
	var trailing any
	if err = decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return false, errors.New("runtime ownership metadata has trailing content")
	}
	return true, nil
}
