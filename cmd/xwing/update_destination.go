package main

import (
	"debug/buildinfo"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

func readOnlyInstallPath(tool string) (string, string) {
	destination := func(dir string) (string, string) {
		if !filepath.IsAbs(dir) {
			return "", "native install directory is not absolute"
		}
		return filepath.Join(dir, tool), ""
	}
	if dir := os.Getenv("GOBIN"); dir != "" {
		return destination(dir)
	}
	user := map[string]string{}
	envFile := os.Getenv("GOENV")
	if envFile != "off" {
		if envFile == "" {
			dir, err := os.UserConfigDir()
			if err != nil {
				return "", "Go user configuration location is unknown"
			}
			envFile = filepath.Join(dir, "go", "env")
		}
		if !filepath.IsAbs(envFile) {
			return "", "relative GOENV cannot establish an install destination"
		}
		var err error
		user, err = readGoEnvironment(envFile)
		if err != nil {
			return "", "Go user configuration is unreadable"
		}
	}
	if dir := user["GOBIN"]; dir != "" {
		return destination(dir)
	}
	root := user["GOROOT"]
	if root == "" {
		root = os.Getenv("GOROOT")
	}
	if root == "" {
		goPath, err := exec.LookPath("go")
		if err != nil {
			return "", "Go distribution is unavailable; set GOBIN to name the install target"
		}
		goPath, err = filepath.EvalSymlinks(goPath)
		if err != nil {
			return "", "Go executable location is unavailable"
		}
		file, err := os.OpenFile(goPath, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return "", "Go executable cannot be inspected"
		}
		stat, err := file.Stat()
		if err != nil || !stat.Mode().IsRegular() {
			file.Close()
			return "", "Go executable is not regular"
		}
		info, err := buildinfo.Read(file)
		file.Close()
		if err != nil || info.Path != "cmd/go" {
			return "", "Go wrapper distribution is unknown; set GOBIN to name the install target"
		}
		for _, possible := range []string{filepath.Dir(filepath.Dir(goPath)), filepath.Dir(filepath.Dir(filepath.Dir(goPath)))} {
			if stat, e := os.Stat(filepath.Join(possible, "pkg", "tool")); e == nil && stat.IsDir() {
				root = possible
				break
			}
		}
		if root == "" {
			return "", "Go distribution location is unknown; set GOBIN to name the install target"
		}
	}
	if !filepath.IsAbs(root) {
		return "", "relative GOROOT cannot establish an install destination"
	}
	distribution, err := readGoEnvironment(filepath.Join(root, "go.env"))
	if err != nil {
		return "", "Go distribution configuration is unreadable"
	}
	for key, value := range distribution {
		if _, present := user[key]; !present {
			user[key] = value
		}
	}
	if dir := user["GOBIN"]; dir != "" {
		return destination(dir)
	}
	gopath := os.Getenv("GOPATH")
	if gopath == "" {
		gopath = user["GOPATH"]
	}
	if gopath == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", "default GOPATH is unavailable"
		}
		gopath = filepath.Join(home, "go")
	}
	paths := filepath.SplitList(gopath)
	for _, path := range paths {
		if !filepath.IsAbs(path) {
			return "", "native GOPATH is not absolute"
		}
	}
	if len(paths) == 0 || !filepath.IsAbs(paths[0]) {
		return "", "native GOPATH is not absolute"
	}
	return destination(filepath.Join(paths[0], "bin"))
}

func readGoEnvironment(path string) (map[string]string, error) {
	values := map[string]string{}
	resolved, err := filepath.EvalSymlinks(path)
	if os.IsNotExist(err) {
		return values, nil
	}
	if err != nil {
		return nil, err
	}
	body, err := versionModuleBytes(resolved)
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(string(body), "\n") {
		key, value, found := strings.Cut(line, "=")
		if !found {
			continue
		}
		switch key {
		case "GOBIN", "GOPATH", "GOROOT":
			values[key] = value
		}
	}
	return values, nil
}
