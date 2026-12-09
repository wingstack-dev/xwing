package main

import (
	"bytes"
	"debug/buildinfo"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
)

func readUpdateArtifact(path string) (updateBuild, bool, string) {
	result := updateBuild{Path: path}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return result, true, "install target missing"
	}
	if err != nil {
		return result, false, "installed artifact is unreadable"
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return result, false, "installed target is not a regular executable"
	}
	if err = syscall.Access(path, 1); err != nil {
		return result, false, "installed target is not executable"
	}
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return result, false, "installed artifact is unreadable"
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return result, false, "installed artifact is unavailable"
	}
	build, err := buildinfo.Read(file)
	if err != nil {
		return result, false, "installed artifact has no readable Go build metadata"
	}
	if build.Path != "github.com/wingstack-dev/xwing/cmd/xwing" {
		return result, false, "installed artifact belongs to another command"
	}
	nativeRevision, nativeModified := "", ""
	for _, setting := range build.Settings {
		switch setting.Key {
		case "vcs.revision":
			result.Revision = setting.Value
		case "vcs.modified":
			if setting.Value == "true" || setting.Value == "false" {
				dirty := setting.Value == "true"
				result.Dirty = &dirty
			}
		}
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return result, false, "installed artifact is unreadable"
	}
	// bug: Trimpath omits linker flags from Go build settings; the stamped value survives.
	stamp, err := readArtifactStamp(file)
	if err != nil {
		return result, false, "installed artifact is unreadable"
	}
	if stamp != "" {
		fields := strings.Split(stamp, ":")
		nativeRevision, nativeModified = fields[1], fields[2]
	}

	if nativeRevision != "" {
		result.Revision = nativeRevision
		dirty := nativeModified == "true"
		result.Dirty = &dirty
	}
	if !canonicalBuildRevision(result.Revision) {
		result.Revision = ""
		result.Dirty = nil
		return result, false, "installed artifact has no full commit identity"
	}
	if result.Dirty == nil {
		return result, false, "installed artifact dirty state is unknown"
	}
	return result, false, ""
}

func readArtifactStamp(reader io.Reader) (string, error) {
	prefix := []byte("xwing-build-identity:")
	const maxStamp = len("xwing-build-identity:") + 64 + 1 + 5 + len(":end")
	buffer := make([]byte, 64*1024+maxStamp)
	retained := 0
	found := ""
	for {
		n, err := reader.Read(buffer[retained:])
		data := buffer[:retained+n]
		remaining := data
		for {
			start := bytes.Index(remaining, prefix)
			if start < 0 {
				break
			}
			candidate := remaining[start:]
			if len(candidate) > maxStamp {
				candidate = candidate[:maxStamp]
			}
			fields := strings.SplitN(string(candidate), ":", 4)
			if len(fields) == 4 && canonicalBuildRevision(fields[1]) && (fields[2] == "true" || fields[2] == "false") && strings.HasPrefix(fields[3], "end") {
				stamp := string(prefix) + fields[1] + ":" + fields[2] + ":end"
				if found != "" && found != stamp {
					return "", fmt.Errorf("conflicting artifact identities")
				}
				found = stamp
			}
			remaining = remaining[start+len(prefix):]
		}
		if err == io.EOF {
			return found, nil
		}
		if err != nil {
			return "", err
		}
		retained = min(len(data), maxStamp)
		copy(buffer, data[len(data)-retained:])
	}
}
