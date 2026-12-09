package projectenv

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"gopkg.in/yaml.v3"
)

const maxManifestBytes = 1024 * 1024

// ManifestPresent reports a regular YAML declaration or an actionable migration error.
// It reads metadata only, so callers can discover configuration without opening it.
func ManifestPresent(dir string) (bool, error) {
	if _, err := os.Lstat(filepath.Join(dir, LegacyManifestName)); err == nil {
		return false, fmt.Errorf("%s is no longer supported; convert it to %s and remove the JSON file before continuing", LegacyManifestName, ManifestName)
	} else if !os.IsNotExist(err) {
		return false, err
	}
	info, err := os.Lstat(filepath.Join(dir, ManifestName))
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("%s must be a regular file", ManifestName)
	}
	return true, nil
}

func loadManifest(dir string) (Manifest, error) {
	var manifest Manifest
	present, err := ManifestPresent(dir)
	if err != nil || !present {
		return manifest, err
	}
	file, err := os.OpenFile(filepath.Join(dir, ManifestName), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return manifest, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return manifest, err
	}
	if !info.Mode().IsRegular() {
		return manifest, fmt.Errorf("%s must be a regular file", ManifestName)
	}
	data, err := io.ReadAll(io.LimitReader(file, maxManifestBytes+1))
	if err != nil {
		return manifest, err
	}
	if len(data) > maxManifestBytes {
		return manifest, fmt.Errorf("%s exceeds the 1 MiB manifest limit", ManifestName)
	}
	return parseManifest(data)
}

func parseManifest(data []byte) (Manifest, error) {
	var manifest Manifest
	if len(data) > maxManifestBytes {
		return manifest, fmt.Errorf("%s exceeds the 1 MiB manifest limit", ManifestName)
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&manifest); err != nil {
		return manifest, fmt.Errorf("read %s: %w", ManifestName, err)
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return manifest, fmt.Errorf("%s must contain exactly one YAML document", ManifestName)
	}
	var document yaml.Node
	if err := yaml.Unmarshal(data, &document); err != nil {
		return manifest, fmt.Errorf("read %s: %w", ManifestName, err)
	}
	if len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
		return manifest, fmt.Errorf("%s must contain a YAML mapping", ManifestName)
	}
	return manifest, nil
}
