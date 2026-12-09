package projectenv

import (
	"os"
	"path/filepath"
	"testing"
)

func setupConfigHome(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	return dir
}

func writeCentralEnv(t *testing.T, app, name, body string, mode os.FileMode) string {
	t.Helper()
	dir := filepath.Join(ConfigRoot(), app)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	// safety: WriteFile applies the umask, stripping the very bits these cases test.
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRepoConfigDirIsTheAppsOwnDirectoryUnderConfigRoot(t *testing.T) {
	configHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configHome)

	dir, err := RepoConfigDir("myrepo")
	if err != nil {
		t.Fatalf("repo config dir: %v", err)
	}
	if want := filepath.Join(configHome, "myrepo"); dir != want {
		t.Errorf("RepoConfigDir = %s, want %s with nothing between the config root and the app", dir, want)
	}
}

func TestAuditConfigPermsReportsAPopulatedFileReadableBeyondItsOwner(t *testing.T) {
	setupConfigHome(t)
	writeCentralEnv(t, "sparkwing", ".env-local", "GITHUB_TOKEN=ghp_secret\n", 0o644)

	res, err := AuditConfigPerms()
	if err != nil {
		t.Fatalf("audit: %v", err)
	}
	if res.Checked != 1 {
		t.Errorf("checked = %d, want 1", res.Checked)
	}
	if len(res.Issues) != 1 {
		t.Fatalf("issues = %+v, want one", res.Issues)
	}
	got := res.Issues[0]
	if got.Path != filepath.Join("sparkwing", ".env-local") {
		t.Errorf("path = %s, want it relative to the config root", got.Path)
	}
	if got.Mode != "0644" {
		t.Errorf("mode = %s, want 0644", got.Mode)
	}
	if !got.HoldsValues {
		t.Error("holds_values = false for a file carrying a token")
	}
}

func TestAuditConfigPermsPassesWhenEveryShapeIsOwnerOnly(t *testing.T) {
	setupConfigHome(t)
	writeCentralEnv(t, "sparkwing", ".env-local", "GITHUB_TOKEN=ghp_secret\n", secretFileMode)
	writeCentralEnv(t, "beacon", ".env-prod-overrides", "", secretFileMode)

	res, err := AuditConfigPerms()
	if err != nil {
		t.Fatalf("audit: %v", err)
	}
	if len(res.Issues) != 0 {
		t.Errorf("issues = %+v, want none; an owner-only profile is clean", res.Issues)
	}
	if res.Checked != 2 {
		t.Errorf("checked = %d, want every managed profile inspected", res.Checked)
	}
}

func TestAuditConfigPermsReportsAGroupReadableFile(t *testing.T) {
	setupConfigHome(t)
	writeCentralEnv(t, "sparkwing", ".env-local", "TOKEN=x\n", 0o640)

	res, err := AuditConfigPerms()
	if err != nil {
		t.Fatalf("audit: %v", err)
	}
	if len(res.Issues) != 1 || res.Issues[0].Mode != "0640" {
		t.Errorf("issues = %+v, want the group-readable file reported", res.Issues)
	}
}

func TestAuditConfigPermsSeparatesAnEmptyPlaceholderFromALiveSecret(t *testing.T) {
	setupConfigHome(t)
	writeCentralEnv(t, "beacon", ".env-local-overrides", "\n# nothing set yet\n\n", 0o644)

	res, err := AuditConfigPerms()
	if err != nil {
		t.Fatalf("audit: %v", err)
	}
	if len(res.Issues) != 1 {
		t.Fatalf("issues = %+v, want the placeholder reported", res.Issues)
	}
	if res.Issues[0].HoldsValues {
		t.Error("holds_values = true for a file of comments and blank lines")
	}
}

func TestAuditConfigPermsIgnoresTheLoaderAndUnrelatedFiles(t *testing.T) {
	setupConfigHome(t)
	writeCentralEnv(t, "sparkwing", ".env-load", "#!/usr/bin/env bash\n", 0o644)
	writeCentralEnv(t, "sparkwing", "config.yaml", "models: {}\n", 0o644)
	// safety: direnv's .envrc names secrets rather than holding them.
	writeCentralEnv(t, "sparkwing", ".envrc", "dotenv\n", 0o644)

	res, err := AuditConfigPerms()
	if err != nil {
		t.Fatalf("audit: %v", err)
	}
	if res.Checked != 0 || len(res.Issues) != 0 {
		t.Errorf("checked = %d, issues = %+v; the tracked loader and ordinary config are not secrets", res.Checked, res.Issues)
	}
}

func TestAuditConfigPermsSkipsSymlinks(t *testing.T) {
	setupConfigHome(t)
	target := writeCentralEnv(t, "sparkwing", ".env-local", "TOKEN=x\n", secretFileMode)
	farm := filepath.Join(ConfigRoot(), "harbor")
	if err := os.MkdirAll(farm, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(farm, ".env-local")); err != nil {
		t.Fatal(err)
	}

	res, err := AuditConfigPerms()
	if err != nil {
		t.Fatalf("audit: %v", err)
	}
	if len(res.Issues) != 0 {
		t.Errorf("issues = %+v; a link carries no mode of its own", res.Issues)
	}
	if res.Checked != 1 {
		t.Errorf("checked = %d, want the target counted once, not once per link", res.Checked)
	}
}

// Older binaries keep writing the layout they were built with, so an exposed
// file can land below the depth the current resolver writes to.
func TestAuditConfigPermsReportsAnExposedFileAtAnyDepth(t *testing.T) {
	setupConfigHome(t)
	writeCentralEnv(t, filepath.Join("bitwing", "atlas"), ".env-local", "GITHUB_TOKEN=ghp_previous\n", 0o644)
	writeCentralEnv(t, "beacon", ".env-local", "TOKEN=x\n", secretFileMode)

	res, err := AuditConfigPerms()
	if err != nil {
		t.Fatalf("audit: %v", err)
	}
	if res.Checked != 2 {
		t.Errorf("checked = %d, want both files inspected", res.Checked)
	}
	if len(res.Issues) != 1 {
		t.Fatalf("issues = %+v, want the nested file reported", res.Issues)
	}
	if want := filepath.Join("bitwing", "atlas", ".env-local"); res.Issues[0].Path != want {
		t.Errorf("path = %s, want %s", res.Issues[0].Path, want)
	}
}

func TestAuditConfigPermsFailsWhenTheConfigRootIsAbsent(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "absent"))

	res, err := AuditConfigPerms()
	if err == nil {
		t.Fatalf("audit = %+v, want an error rather than a clean report over a directory it never read", res)
	}
}

func TestAuditConfigPermsFailsWhenADirectoryCannotBeRead(t *testing.T) {
	requireUnprivileged(t)
	setupConfigHome(t)
	writeCentralEnv(t, "sparkwing", ".env-local", "TOKEN=x\n", 0o644)
	sealDir(t, filepath.Join(ConfigRoot(), "beacon"))

	res, err := AuditConfigPerms()
	if err == nil {
		t.Fatalf("audit = %+v, want an error rather than a report over a directory it could not enter", res)
	}
	if len(res.Issues) != 0 || res.Checked != 0 {
		t.Errorf("audit = %+v; a walk that stopped early must report nothing, not the part it managed", res)
	}
}

// sealDir's cleanup restores the mode before t.TempDir removes the tree, since
// cleanups run last-registered first.
func sealDir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
}

func requireUnprivileged(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root ignores the permission bits this case depends on")
	}
}
