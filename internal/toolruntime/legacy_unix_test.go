//go:build linux || darwin

package toolruntime

import (
	"encoding/json"
	"os"
	"os/exec"
	"syscall"
	"testing"
)

func TestLegacyStopRefusesLiveRecordedGroupWithoutSignaling(t *testing.T) {
	s := fixture(t, "sparkwing", "exit 0\n")
	s.RuntimeContract = 1
	if err := os.MkdirAll(s.RuntimeRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	child := exec.Command("sleep", "60")
	child.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = child.Process.Kill(); _ = child.Wait() }()
	info := processInfo{PID: child.Process.Pid, Birth: "legacy", Binary: s.Binary}
	data, err := json.Marshal(struct{ Dashboard, Daemon processInfo }{info, info})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dashboardPath(s), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Stop(s); err == nil {
		t.Fatal("live legacy group accepted")
	}
	if err := syscall.Kill(child.Process.Pid, 0); err != nil {
		t.Fatalf("legacy check signaled process: %v", err)
	}
}

func TestLegacyStopPermitsEmptyRuntimeWithoutCreatingLock(t *testing.T) {
	s := fixture(t, "bitwing", "exit 0\n")
	s.RuntimeContract = 1
	if err := os.MkdirAll(s.RuntimeRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := Stop(s); err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(s.RuntimeRoot)
	if err != nil || len(files) != 0 {
		t.Fatalf("legacy check wrote state: %v %v", files, err)
	}
}
