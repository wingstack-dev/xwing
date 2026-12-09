package candidate

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestManagerUsesRunningImageOnLinux(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux running-image contract")
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("XWING_MANAGER_IMAGE_TEST_MODE") == "child" {
		replacement := executable + ".replacement"
		if err = os.WriteFile(replacement, []byte("#!/bin/sh\nexit 42\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err = os.Rename(replacement, executable); err != nil {
			t.Fatal(err)
		}
		store := Store{Root: t.TempDir(), Manager: executable}
		_, digest, err := store.snapshotManager()
		if err != nil {
			t.Fatal(err)
		}
		fmt.Println("running-image=" + digest)
		return
	}
	bytes, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	expected := sha256.Sum256(bytes)
	copyPath := filepath.Join(t.TempDir(), "temporary-manager")
	if err = os.WriteFile(copyPath, bytes, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(copyPath, "-test.run=^TestManagerUsesRunningImageOnLinux$")
	cmd.Env = append(os.Environ(), "XWING_MANAGER_IMAGE_TEST_MODE=child")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("running image probe: %v %s", err, output)
	}
	if !strings.Contains(string(output), "running-image="+hex.EncodeToString(expected[:])) {
		t.Fatalf("snapshotted replacement instead of running image: %s", output)
	}
}
