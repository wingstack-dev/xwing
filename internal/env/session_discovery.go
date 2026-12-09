package env

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
)

const (
	sessionDiscoveryIndexVersion = 2
	// The bound makes a damaged or adversarial XWING_HOME fail explicitly instead of
	// turning one lookup into an unbounded filesystem walk.
	maxSessionDiscoveryEntries = 10_000
)

type sessionDiscoveryFile struct {
	Path       string `json:"path"`
	Size       int64  `json:"size"`
	ModifiedNS int64  `json:"modified_ns"`
	Mode       uint32 `json:"mode"`
}

type sessionDiscoveryRoot struct {
	Path       string `json:"path"`
	Exists     bool   `json:"exists"`
	ModifiedNS int64  `json:"modified_ns,omitempty"`
	Mode       uint32 `json:"mode,omitempty"`
}

type sessionDiscoveryState struct {
	Roots     []sessionDiscoveryRoot `json:"roots"`
	Manifests []sessionDiscoveryFile `json:"manifests"`
}

type sessionDiscoveryIndex struct {
	Version  int                   `json:"version"`
	State    sessionDiscoveryState `json:"state"`
	Sessions []Session             `json:"sessions"`
}

func sessionDiscoveryIndexPath() string {
	return filepath.Join(Home(), "sessions.index.json")
}

// discoverSessions keeps repository lookup observational: a validated cache is used
// without a lock, writable callers serialize a legacy refresh, and sandboxed
// callers that cannot create the refresh lock scan the bounded metadata roots.
func discoverSessions(migrate func() error, lock func() (func(), error)) ([]Session, error) {
	if sessions, valid := readValidSessionDiscoveryIndex(); valid {
		return sessions, nil
	}

	if err := migrate(); err != nil {
		if discoveryWriteDenied(err) {
			return loadStableDiscoverySessions()
		}
		return nil, err
	}

	release, err := lock()
	if err != nil {
		if discoveryWriteDenied(err) {
			return loadStableDiscoverySessions()
		}
		return nil, err
	}
	defer release()

	// safety: another process may have refreshed the cache while this caller waited.
	if sessions, valid := readValidSessionDiscoveryIndex(); valid {
		return sessions, nil
	}
	sessions, state, err := loadStableDiscoverySessionsWithState()
	if err != nil {
		return nil, err
	}
	index := sessionDiscoveryIndex{Version: sessionDiscoveryIndexVersion, State: state, Sessions: sessions}
	if err := writeSessionDiscoveryIndex(index); err != nil && !discoveryWriteDenied(err) {
		return nil, fmt.Errorf("refresh session discovery index: %w", err)
	}
	return sessions, nil
}

func readValidSessionDiscoveryIndex() ([]Session, bool) {
	data, err := os.ReadFile(sessionDiscoveryIndexPath())
	if err != nil {
		return nil, false
	}
	var index sessionDiscoveryIndex
	if json.Unmarshal(data, &index) != nil || index.Version != sessionDiscoveryIndexVersion {
		return nil, false
	}
	for _, session := range index.Sessions {
		if session.ID == "" {
			return nil, false
		}
	}
	state, err := scanSessionDiscoveryState()
	if err != nil || !reflect.DeepEqual(state, index.State) {
		return nil, false
	}
	return index.Sessions, true
}

func loadStableDiscoverySessions() ([]Session, error) {
	sessions, _, err := loadStableDiscoverySessionsWithState()
	return sessions, err
}

func loadStableDiscoverySessionsWithState() ([]Session, sessionDiscoveryState, error) {
	// safety: per-session writers atomically replace a manifest, so retry once if one changes
	// between the inventory and the parse.
	for attempt := 0; attempt < 2; attempt++ {
		before, err := scanSessionDiscoveryState()
		if err != nil {
			return nil, sessionDiscoveryState{}, err
		}
		sessions, err := loadSessions()
		if err != nil {
			return nil, sessionDiscoveryState{}, err
		}
		after, err := scanSessionDiscoveryState()
		if err != nil {
			return nil, sessionDiscoveryState{}, err
		}
		if reflect.DeepEqual(before, after) {
			return sessions, after, nil
		}
	}
	return nil, sessionDiscoveryState{}, fmt.Errorf("session metadata changed repeatedly during discovery; retry the lookup")
}

func scanSessionDiscoveryState() (sessionDiscoveryState, error) {
	var state sessionDiscoveryState
	for _, root := range []string{SessionsRoot(), filepath.Join(Home(), "sessions")} {
		rootState := sessionDiscoveryRoot{Path: root}
		info, err := os.Stat(root)
		if os.IsNotExist(err) {
			state.Roots = append(state.Roots, rootState)
			continue
		}
		if err != nil {
			return sessionDiscoveryState{}, fmt.Errorf("inspect session root %s: %w", root, err)
		}
		if !info.IsDir() {
			return sessionDiscoveryState{}, fmt.Errorf("session root %s is not a directory", root)
		}
		rootState.Exists = true
		rootState.ModifiedNS = info.ModTime().UnixNano()
		rootState.Mode = uint32(info.Mode())
		state.Roots = append(state.Roots, rootState)

		entries, err := os.ReadDir(root)
		if err != nil {
			return sessionDiscoveryState{}, fmt.Errorf("read session root %s: %w", root, err)
		}
		if len(entries) > maxSessionDiscoveryEntries {
			return sessionDiscoveryState{}, fmt.Errorf("session root %s has %d entries; discovery limit is %d", root, len(entries), maxSessionDiscoveryEntries)
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			manifest := filepath.Join(root, entry.Name(), ".xwing")
			manifestInfo, statErr := os.Stat(manifest)
			if os.IsNotExist(statErr) {
				manifest = filepath.Join(root, entry.Name(), "environment.json")
				manifestInfo, statErr = os.Stat(manifest)
			}
			if os.IsNotExist(statErr) {
				continue
			}
			if statErr != nil {
				return sessionDiscoveryState{}, fmt.Errorf("inspect session manifest %s: %w", manifest, statErr)
			}
			if !manifestInfo.Mode().IsRegular() {
				return sessionDiscoveryState{}, fmt.Errorf("session manifest %s is not a regular file", manifest)
			}
			file, openErr := os.Open(manifest)
			if openErr != nil {
				return sessionDiscoveryState{}, fmt.Errorf("open session manifest %s: %w", manifest, openErr)
			}
			if closeErr := file.Close(); closeErr != nil {
				return sessionDiscoveryState{}, fmt.Errorf("close session manifest %s: %w", manifest, closeErr)
			}
			state.Manifests = append(state.Manifests, sessionDiscoveryFile{
				Path: manifest, Size: manifestInfo.Size(), ModifiedNS: manifestInfo.ModTime().UnixNano(), Mode: uint32(manifestInfo.Mode()),
			})
		}
	}
	sort.Slice(state.Manifests, func(i, j int) bool { return state.Manifests[i].Path < state.Manifests[j].Path })
	return state, nil
}

func writeSessionDiscoveryIndex(index sessionDiscoveryIndex) error {
	data, err := json.Marshal(index)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(Home(), ".sessions-index-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, sessionDiscoveryIndexPath())
}

func discoveryWriteDenied(err error) bool {
	return errors.Is(err, fs.ErrPermission)
}
