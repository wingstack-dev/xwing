package projectenv

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func fixture(t *testing.T) Project {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "missing-config"))
	path := t.TempDir()
	p, e := Open(path, "demo", "")
	if e != nil {
		t.Fatal(e)
	}
	p.Manifest.Profiles = []string{"local", "prod"}
	return p
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if e := os.MkdirAll(filepath.Dir(path), 0o755); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(path, []byte(body), 0o600); e != nil {
		t.Fatal(e)
	}
}

func TestReadOnlyAndInitPreservation(t *testing.T) {
	p := fixture(t)
	if _, e := p.Resolve(map[string]string{}); e != nil {
		t.Fatal(e)
	}
	if _, e := p.Files(); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(ConfigRoot()); !os.IsNotExist(e) {
		t.Fatal("inspection created state")
	}
	if _, e := p.Init(true, false); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(ConfigRoot()); !os.IsNotExist(e) {
		t.Fatal("dry run created state")
	}
	if _, e := p.Init(false, false); e != nil {
		t.Fatal(e)
	}
	secret := filepath.Join(p.Dir, ".env-local")
	write(t, secret, "TOKEN=keep\n")
	if _, e := p.Init(false, false); e != nil {
		t.Fatal(e)
	}
	b, _ := os.ReadFile(secret)
	if string(b) != "TOKEN=keep\n" {
		t.Fatal("init reset credential")
	}
	fi, _ := os.Stat(secret)
	if fi.Mode().Perm() != 0o600 {
		t.Fatal("secret mode")
	}
	write(t, filepath.Join(p.Path, ".env-load"), "custom loader\n")
	if _, e := p.Init(false, false); e == nil {
		t.Fatal("overwrote edited loader")
	}
}

func TestLinkRepairsStaleAndRefusesRegular(t *testing.T) {
	p := fixture(t)
	write(t, filepath.Join(p.Dir, ".env-local"), "TOKEN=keep\n")
	dest := filepath.Join(p.Path, ".env-local")
	if e := os.Symlink("/old/laptop/.env-local", dest); e != nil {
		t.Fatal(e)
	}
	if _, e := p.Link(true); e != nil {
		t.Fatal(e)
	}
	target, _ := os.Readlink(dest)
	if target != "/old/laptop/.env-local" {
		t.Fatal("dry-run changed link")
	}
	if _, e := p.Link(false); e != nil {
		t.Fatal(e)
	}
	target, _ = os.Readlink(dest)
	if target != filepath.Join(p.Dir, ".env-local") {
		t.Fatal(target)
	}
	os.Remove(dest)
	write(t, dest, "owned")
	if _, e := p.Link(false); e == nil {
		t.Fatal("overwrote regular file")
	}
}

func TestLiteralResolutionRedactionAndAmbientEmpty(t *testing.T) {
	p := fixture(t)
	pub := false
	d := "fallback"
	p.Manifest.Variables = map[string]Variable{"PORT": {Secret: &pub, Default: &d}, "TOKEN": {Required: true}}
	write(t, filepath.Join(p.Dir, ".env-local"), "export TOKEN='base'\nPAYLOAD='$(touch /tmp/never-run)\nsecond line'\n")
	write(t, filepath.Join(p.Dir, ".env-local-overrides"), "TOKEN=profile\n")
	r, e := p.Resolve(map[string]string{"TOKEN": ""})
	if e != nil {
		t.Fatal(e)
	}
	if r.Values["TOKEN"] != "" || r.Check() == nil {
		t.Fatal("explicit empty must win and fail required")
	}
	if r.Values["PAYLOAD"] != "$(touch /tmp/never-run)\nsecond line" {
		t.Fatalf("literal multiline %q", r.Values["PAYLOAD"])
	}
	b, _ := json.Marshal(r.Variables)
	if strings.Contains(string(b), "touch") || strings.Contains(string(b), "profile") {
		t.Fatal("secret appeared in inspection")
	}
	if !strings.Contains(string(b), "fallback") {
		t.Fatal("public default absent")
	}
}

func TestProfileRestoreAndManualChanges(t *testing.T) {
	p := fixture(t)
	write(t, filepath.Join(p.Dir, ".env-local"), "BASE=base\n")
	write(t, filepath.Join(p.Dir, ".env-local-overrides"), "ONLY_LOCAL=local\nTOKEN=local\n")
	write(t, filepath.Join(p.Dir, ".env-prod-overrides"), "TOKEN=prod\n")
	ambient := map[string]string{"KEEP": "initial"}
	r, e := p.Resolve(ambient)
	if e != nil {
		t.Fatal(e)
	}
	script, e := r.Shell(ambient)
	if e != nil {
		t.Fatal(e)
	}
	_ = script
	state := shellState{Before: map[string]*string{}, Applied: r.Values}
	for k := range r.Values {
		state.Before[k] = nil
	}
	data, _ := json.Marshal(state)
	next := map[string]string{"KEEP": "initial", StateName: base64.StdEncoding.EncodeToString(data)}
	for k, v := range r.Values {
		next[k] = v
	}
	p.Profile = "prod"
	r, e = p.Resolve(next)
	if e != nil {
		t.Fatal(e)
	}
	if _, ok := r.Before["ONLY_LOCAL"]; ok {
		t.Fatal("stale local variable retained")
	}
	if r.Values["TOKEN"] != "prod" {
		t.Fatal(r.Values)
	}
	next["TOKEN"] = "manual"
	r, e = p.Resolve(next)
	if e != nil {
		t.Fatal(e)
	}
	if r.Values["TOKEN"] != "manual" {
		t.Fatal("manual override lost")
	}
}

func TestAdoptPreservesAndRefusesCollision(t *testing.T) {
	p := fixture(t)
	file := filepath.Join(p.Path, ".env-local")
	write(t, file, "TOKEN=secret\n")
	if _, e := p.Adopt(file, true); e != nil {
		t.Fatal(e)
	}
	fi, _ := os.Lstat(file)
	if !fi.Mode().IsRegular() {
		t.Fatal("dry-run modified file")
	}
	if _, e := p.Adopt(file, false); e != nil {
		t.Fatal(e)
	}
	target, _ := os.Readlink(file)
	if target != filepath.Join(p.Dir, ".env-local") {
		t.Fatal(target)
	}
	if _, e := p.Adopt(file, false); e == nil {
		t.Fatal("adopt accepted a symlink")
	}
}

func TestGitWorktreeAndSecondMachineUseStableProject(t *testing.T) {
	p := fixture(t)
	git := func(args ...string) {
		t.Helper()
		c := exec.Command("git", args...)
		if b, e := c.CombinedOutput(); e != nil {
			t.Fatalf("git %v: %v %s", args, e, b)
		}
	}
	git("-C", p.Path, "init", "-q")
	git("-C", p.Path, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "core.hooksPath=/dev/null", "commit", "--allow-empty", "-qm", "fixture")
	worktree := filepath.Join(t.TempDir(), "branch-not-project")
	git("-C", p.Path, "worktree", "add", "-qb", "fixture-branch", worktree)
	ordinary, e := Open(p.Path, "", "")
	if e != nil {
		t.Fatal(e)
	}
	isolated, e := Open(worktree, "", "")
	if e != nil {
		t.Fatal(e)
	}
	if isolated.Manifest.Project != ordinary.Manifest.Project || isolated.Dir != ordinary.Dir {
		t.Fatal("worktree selected a separate credential store")
	}
	if _, e = p.Init(false, false); e != nil {
		t.Fatal(e)
	}
	write(t, filepath.Join(p.Dir, ".env-local"), "TOKEN=first-machine-only\n")
	second := t.TempDir()
	for _, name := range []string{ManifestName, ".env-load"} {
		b, e := os.ReadFile(filepath.Join(p.Path, name))
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(filepath.Join(second, name), b, 0o644); e != nil {
			t.Fatal(e)
		}
	}
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "second-config"))
	migrated, e := Open(second, "", "")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = migrated.Init(false, false); e != nil {
		t.Fatal(e)
	}
	r, e := migrated.Resolve(map[string]string{})
	if e != nil {
		t.Fatal(e)
	}
	if _, ok := r.Values["TOKEN"]; ok {
		t.Fatal("reconstruction copied a secret")
	}
}

func TestToolInstallerContract(t *testing.T) {
	for _, test := range []struct {
		name  string
		tool  Tool
		valid bool
	}{
		{"bitwing", Tool{Install: []string{"bash", "bin/xwing-install.sh"}, Runtime: "bitwing"}, true},
		{"../bad", Tool{Install: []string{"build"}, Runtime: "bitwing"}, false},
		{"bitwing", Tool{Runtime: "bitwing"}, false},
		{"bitwing", Tool{Install: []string{"build"}}, true},
		{"bitwing", Tool{Install: []string{"build", "bad\x00argument"}, Runtime: "bitwing"}, false},
	} {
		err := Validate(Manifest{Project: "fixture", Tools: map[string]Tool{test.name: test.tool}})
		if (err == nil) != test.valid {
			t.Errorf("%+v: %v", test, err)
		}
	}
}
