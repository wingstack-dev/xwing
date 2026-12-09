package candidate

import (
	"os"
	"path/filepath"
)

// RecordedSessions includes orphaned catalogs so fencing cannot silently miss them.
func (s Store) RecordedSessions() ([]string, error) {
	entries, err := os.ReadDir(s.Root)
	if os.IsNotExist(err) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	result := []string{}
	for _, entry := range entries {
		if !entry.IsDir() || !idPattern.MatchString(entry.Name()) {
			continue
		}
		root := filepath.Join(s.Root, entry.Name())
		tools, err := os.ReadDir(root)
		if err != nil {
			return nil, err
		}
		for _, tool := range tools {
			if !tool.IsDir() || !namePattern.MatchString(tool.Name()) {
				continue
			}
			found := false
			for _, name := range []string{"record.json", "pending-install.json"} {
				if _, err = os.Lstat(filepath.Join(root, tool.Name(), name)); err == nil {
					found = true
					break
				} else if !os.IsNotExist(err) {
					return nil, err
				}
			}
			if found {
				result = append(result, entry.Name())
				break
			}
		}
	}
	return result, nil
}
