package toolruntime

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/wingstack-dev/xwing/internal/processowner"
)

type processInfo struct {
	Owner      processowner.Reference `json:"owner,omitempty"`
	controller *processowner.Process
	PID        int    `json:"pid"`
	Birth      string `json:"birth"`
	Binary     string `json:"binary"`
}

func recordDaemon(s Spec, info processInfo) (func(), error) {
	data, err := json.Marshal(info)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(s.RuntimeRoot, "daemon.json")
	if err := noSymlink(path); err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return nil, err
	}
	return func() { _ = os.Remove(path) }, nil
}

func ownedDaemonPID(s Spec) int {
	path := filepath.Join(s.RuntimeRoot, "daemon.json")
	if err := noSymlink(path); err != nil {
		return 0
	}
	var info processInfo
	present, err := readRuntimeJSON(path, &info, 4096)
	if err != nil || !present || info.PID <= 0 || info.Binary != s.Binary {
		return 0
	}
	if validateProcessOwner(s, info) != nil {
		return 0
	}
	alive, err := ownedServiceAlive(info)
	if err != nil || !alive {
		return 0
	}

	return info.PID
}
