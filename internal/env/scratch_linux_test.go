package env

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestScratchScansReportUnreadableTrees(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission checks require an unprivileged user")
	}
	for _, target := range []string{"root", "session", "payload"} {
		t.Run(target, func(t *testing.T) {
			t.Setenv("XWING_HOME", t.TempDir())
			root := filepath.Join(Home(), "scratch")
			session := filepath.Join(root, "session")
			payload := filepath.Join(session, "run-fixture", "tmp")
			writeTree(t, filepath.Join(payload, "keep"), "retained")
			paths := map[string]string{"root": root, "session": session, "payload": payload}
			path := paths[target]
			if err := os.Chmod(path, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.Chmod(path, 0o700); err != nil {
					t.Error(err)
				}
			})
			var unreadable []Unreadable
			if target != "payload" {
				report, err := ReclaimableItems(ReclaimOptions{Now: time.Now()})
				if err != nil {
					t.Fatalf("reclaim stopped at unreadable %s: %v", target, err)
				}
				unreadable = report.Unreadable
			} else {
				trim, err := TrimStorage(time.Now(), 1<<60, 1<<60, time.Hour, true)
				if err != nil || trim.Measured {
					t.Fatalf("maintenance reported partial scratch measurement as complete: %+v %v", trim, err)
				}
				unreadable = trim.Unreadable
			}
			if len(unreadable) != 1 || unreadable[0].Path != path || !errors.Is(unreadable[0].err, fs.ErrPermission) {
				t.Fatalf("unreadable %s reported as %+v", target, unreadable)
			}
		})
	}
}

func TestFinishedScratchRemovesOwnerAfterPayload(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission checks require an unprivileged user")
	}
	run := t.TempDir()
	owner := filepath.Join(run, "owner.json")
	if err := os.WriteFile(owner, []byte("completion"), 0o600); err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(run, "tmp")
	mod := filepath.Join(tmp, "module")
	if err := os.MkdirAll(mod, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mod, "go.mod"), []byte("module fixture"), 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(mod, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(mod, 0o700) })
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	rootWatch, err := unix.InotifyAddWatch(fd, run, unix.IN_DELETE)
	if err != nil {
		t.Fatal(err)
	}
	tmpWatch, err := unix.InotifyAddWatch(fd, tmp, unix.IN_DELETE_SELF)
	if err != nil {
		t.Fatal(err)
	}
	if err := removeFinishedScratch(run); err != nil {
		t.Fatal(err)
	}
	buffer := make([]byte, 4096)
	n, err := unix.Read(fd, buffer)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for offset := 0; offset+16 <= n; {
		watch := int(int32(binary.NativeEndian.Uint32(buffer[offset : offset+4])))
		mask := binary.NativeEndian.Uint32(buffer[offset+4 : offset+8])
		length := int(binary.NativeEndian.Uint32(buffer[offset+12 : offset+16]))
		name := string(bytes.TrimRight(buffer[offset+16:offset+16+length], "\x00"))
		if watch == rootWatch && name == "owner.json" {
			order = append(order, "owner")
		}
		if watch == tmpWatch && mask&unix.IN_DELETE_SELF != 0 {
			order = append(order, "payload")
		}
		offset += 16 + length
	}
	if len(order) != 2 || order[0] != "payload" || order[1] != "owner" {
		t.Fatalf("cleanup destroyed recovery metadata before payload: %v", order)
	}
}
