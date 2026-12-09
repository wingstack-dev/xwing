package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wingstack-dev/xwing/internal/apprun"
	"github.com/wingstack-dev/xwing/internal/env"
)

func deleteCLI(t *testing.T, bin string, args ...string) (envDeleteResult, error) {
	t.Helper()
	cmd := exec.Command(bin, append([]string{"env", "delete"}, args...)...)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	var result envDeleteResult
	if stdout.Len() > 0 {
		if decodeErr := json.Unmarshal([]byte(stdout.String()), &result); decodeErr != nil {
			t.Fatalf("decode: %v %s %s", decodeErr, &stdout, &stderr)
		}
	}
	return result, err
}

func TestEnvDeletePreviewConfirmAndArchive(t *testing.T) {
	bin := buildXwing(t)
	source, s := closeFixture(t)
	file := filepath.Join(s.Repositories[0].Path, "private-note")
	if err := os.WriteFile(file, []byte("preserve"), 0o600); err != nil {
		t.Fatal(err)
	}
	preview, err := deleteCLI(t, bin, "--session", s.ID, "--dry-run", "-o", "json")
	if err != nil || len(preview.Blockers) == 0 || !preview.Worktrees[0].Untracked {
		t.Fatalf("preview %+v %v", preview, err)
	}
	for _, args := range [][]string{{"--confirm", "wrong", "--discard-work"}, {"--confirm", s.ID}, {"--confirm", s.ID, "--discard-work", "--force"}, {"--confirm", s.ID, "--discard-work", "-o", "bad"}} {
		_, err := deleteCLI(t, bin, append([]string{"--session", s.ID}, args...)...)
		if err == nil {
			t.Fatalf("accepted %v", args)
		}
		if _, err := os.Stat(file); err != nil {
			t.Fatal("work lost")
		}
	}
	archived, err := env.ArchiveSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	result, err := deleteCLI(t, bin, "--session", s.ID, "--confirm", s.ID, "--discard-work", "-o", "json")
	if err != nil || !result.Deleted {
		t.Fatalf("delete %+v %v", result, err)
	}
	gitForEnvCLI(t, source, "show-ref", "--verify", "refs/heads/close-fixture")
	if _, err := os.Stat(archived.Repositories[0].Path); !os.IsNotExist(err) {
		t.Fatal("archive retained")
	}
}

func TestEnvDeleteRefusesForegroundAndUnknownOwnership(t *testing.T) {
	bin := buildXwing(t)
	for _, kind := range []string{"foreground", "unknown"} {
		t.Run(kind, func(t *testing.T) {
			_, s := closeFixture(t)
			if kind == "foreground" {
				unlock, err := projectSessionLease(s)
				if err != nil {
					t.Fatal(err)
				}
				defer unlock()
			} else {
				record := apprun.Record{Version: 1, ID: "unverified", Name: "unverified", SessionID: s.ID, Status: apprun.StatusRunning, Supervisor: apprun.ProcessIdentity{PID: os.Getpid()}}
				root := filepath.Join(env.ApplicationRunsRoot(), s.ID, record.ID)
				if err := os.MkdirAll(root, 0o700); err != nil {
					t.Fatal(err)
				}
				data, err := json.Marshal(record)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, "record.json"), data, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			result, err := deleteCLI(t, bin, "--session", s.ID, "--confirm", s.ID, "--discard-work", "-o", "json")
			if err == nil || result.Deleted {
				t.Fatalf("unsafe delete %+v %v", result, err)
			}
			if _, err := os.Stat(s.Repositories[0].Path); err != nil {
				t.Fatal("worktree removed")
			}
		})
	}
}

func TestEnvDeletePlainOutputOverridesJSONDefault(t *testing.T) {
	bin := buildXwing(t)
	_, s := closeFixture(t)
	for _, mode := range [][]string{{"--dry-run"}, {"--confirm", s.ID}} {
		args := append([]string{"env", "delete", "--session", s.ID, "-o", "plain"}, mode...)
		cmd := exec.Command(bin, args...)
		var stdout, stderr strings.Builder
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("plain %v: %v %s", mode, err, &stderr)
		}
		if stdout.String() != s.ID+"\n" {
			t.Fatalf("plain output %q", stdout.String())
		}
	}
}
