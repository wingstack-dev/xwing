package env

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// pnpmManifestLimit bounds the .modules.yaml read; pnpm writes a few kilobytes.
const pnpmManifestLimit = 1 << 20

// sharedPnpmVirtualStore returns the virtual store inside nodeModules whose
// files share blocks with pnpm's content-addressable store, or "" when it
// cannot tell. pnpm imports packages by clone, reflink or hard link when the
// store shares a device with the install, so removing the install frees almost
// none of those blocks; a store on another device forces real copies, which
// count. An install that forced copies onto the same device is undercounted,
// which errs toward keeping storage. pnpm writes the manifest as JSON, whose
// package keys can exceed YAML's 1024-character limit on implicit keys, and
// older releases wrote YAML, so JSON is read first.
func sharedPnpmVirtualStore(nodeModules string) string {
	file, err := os.Open(filepath.Join(nodeModules, ".modules.yaml"))
	if err != nil {
		return ""
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, pnpmManifestLimit))
	if err != nil {
		return ""
	}
	var manifest struct {
		StoreDir        string `json:"storeDir" yaml:"storeDir"`
		VirtualStoreDir string `json:"virtualStoreDir" yaml:"virtualStoreDir"`
	}
	if json.Unmarshal(data, &manifest) != nil && yaml.Unmarshal(data, &manifest) != nil {
		return ""
	}
	if !filepath.IsAbs(manifest.StoreDir) {
		return ""
	}
	virtual := manifest.VirtualStoreDir
	if virtual == "" {
		virtual = ".pnpm"
	}
	if !filepath.IsAbs(virtual) {
		virtual = filepath.Join(nodeModules, virtual)
	}
	virtual = filepath.Clean(virtual)
	if virtual == filepath.Clean(nodeModules) || !pathInside(virtual, nodeModules) {
		return ""
	}
	store, err := os.Stat(manifest.StoreDir)
	if err != nil {
		return ""
	}
	installed, err := os.Lstat(virtual)
	if err != nil || !installed.IsDir() || !sameDevice(store, installed) {
		return ""
	}
	return virtual
}
