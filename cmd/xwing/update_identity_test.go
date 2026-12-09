package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpdateSameRevisionRebuildsDirtyIdentity(t *testing.T) {
	for _, tc := range []struct {
		name                                                    string
		installedDirty, sourceDirty, hiddenIndex, missingTarget bool
	}{{"dirty build", true, false, false, false}, {"dirty source", false, true, false, false}, {"clean", false, false, false, false}, {"uncertain index", false, false, true, false}, {"missing target", false, false, false, true}} {
		t.Run(tc.name, func(t *testing.T) {
			dir, _ := versionFixture(t)
			target := filepath.Join(dir, "cmd", "xwing", "main.go")
			os.MkdirAll(filepath.Dir(target), 0o700)
			os.WriteFile(target, []byte(`package main
import("fmt";"os";"encoding/json";"github.com/wingstack-dev/xwing/internal/buildmeta")
func main(){rev,_,dirty:=buildmeta.Read();if len(os.Args)>1&&os.Args[1]=="version"{json.NewEncoder(os.Stdout).Encode(map[string]any{"tool":"xwing","version":"fixture-installed","commit":rev,"dirty":dirty});return};fmt.Printf("%s %t",rev,dirty)}
`), 0o600)
			for _, name := range []string{"buildmeta", "gitenv"} {
				body, err := os.ReadFile("../../internal/" + name + "/" + name + ".go")
				if err != nil {
					t.Fatal(err)
				}
				dest := filepath.Join(dir, "internal", name, name+".go")
				os.MkdirAll(filepath.Dir(dest), 0o700)
				os.WriteFile(dest, body, 0o600)
			}
			versionFixtureGit(t, dir, "add", ".")
			versionFixtureGit(t, dir, "-c", "core.hooksPath=/dev/null", "commit", "-qm", "buildable")
			rev := versionFixtureGit(t, dir, "rev-parse", "HEAD")
			caller := filepath.Join(t.TempDir(), "caller")
			dirty := "false"
			if tc.installedDirty {
				dirty = "true"
			}
			build := exec.Command("go", "build", "-ldflags", "-X github.com/wingstack-dev/xwing/internal/buildmeta.artifactIdentity=xwing-build-identity:"+rev+":"+dirty+":end", "-o", caller, ".")
			if out, err := build.CombinedOutput(); err != nil {
				t.Fatalf("caller build: %v %s", err, out)
			}
			if tc.sourceDirty {
				versionFixtureGit(t, dir, "config", "status.showUntrackedFiles", "no")
				os.WriteFile(filepath.Join(dir, "draft.md"), []byte("source change"), 0o600)
			}
			if tc.hiddenIndex {
				versionFixtureGit(t, dir, "update-index", "--assume-unchanged", "go.mod")
			}
			gobin := t.TempDir()
			installed := filepath.Join(gobin, "xwing")
			var seeded []byte
			if !tc.missingTarget {
				seeded, _ = os.ReadFile(caller)
				if err := os.WriteFile(installed, seeded, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command(caller, "update", "--dir", dir, "--yes")
			cmd.Env = append(os.Environ(), "GOBIN="+gobin, "HOME="+t.TempDir())
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("update: %v %s", err, out)
			}
			if !tc.installedDirty && !tc.sourceDirty && !tc.hiddenIndex && !tc.missingTarget {
				if !strings.Contains(stderr.String(), "already current") {
					t.Fatalf("clean update: %s", out)
				}
				after, _ := os.ReadFile(installed)
				if !bytes.Equal(after, seeded) {
					t.Fatal("clean update replaced the installed artifact")
				}
				return
			}

			var receipt struct {
				Kind, Status  string
				Before, After updateBuild
			}
			if json.Unmarshal(out, &receipt) != nil || receipt.Kind != "update" || receipt.Status != "updated" || receipt.After.Revision != rev || receipt.After.Path != installed || receipt.After.Dirty == nil || *receipt.After.Dirty != tc.sourceDirty || receipt.Before.Path != installed {
				t.Fatalf("receipt does not describe installed artifact: %s", out)
			}
			identity, err := exec.Command(installed).Output()
			if err != nil {
				t.Fatalf("installed identity: %v %s", err, out)
			}
			wantDirty := "false"
			if tc.sourceDirty {
				wantDirty = "true"
			}
			if string(identity) != rev+" "+wantDirty {
				t.Fatalf("installed identity: %s", identity)
			}
		})
	}
}
