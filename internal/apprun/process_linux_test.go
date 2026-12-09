package apprun

import (
	"errors"
	"os"
	"syscall"
	"testing"
)

func TestProcessLookupClassifiesOnlyESRCHAsDone(t *testing.T) {
	for _, cause := range []error{syscall.ESRCH, os.ErrPermission, syscall.EIO} {
		lookup := &os.PathError{Op: "read", Path: "/proc/fixture/stat", Err: cause}
		got := processLookupError(lookup)
		if errors.Is(cause, syscall.ESRCH) {
			if !errors.Is(got, os.ErrProcessDone) {
				t.Fatalf("vanished process remained uncertain: %v", got)
			}
		} else if !errors.Is(got, lookup) {
			t.Fatalf("inspection error changed: %v", got)
		}
	}
}
