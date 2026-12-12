package env

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// failGitSubcommand puts a git on PATH that exits 128 for the named
// subcommand, as Git does when it cannot run, and runs the real git otherwise.
func failGitSubcommand(t *testing.T, subcommand string) {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	wrapper := "#!/bin/sh\nfor arg in \"$@\"; do\n  if [ \"$arg\" = " + subcommand + " ]; then echo 'fatal: forced failure' >&2; exit 128; fi\ndone\nexec " + real + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestAFailedIgnoreCheckKeepsTheArchive(t *testing.T) {
	s := ignoredDataFixture(t, "check-fails", "private/\n", nil, map[string]string{"private/only-copy.txt": "only copy\n"})
	s = archiveFullTreeForTest(t, s.ID)
	failGitSubcommand(t, "check-ignore")

	if err := archiveDisposableFiles(s.Repositories[0]); err == nil {
		t.Fatal("classification accepted ignored data Git could not classify")
	}
	if l := AssessLifecycle(s, time.Now().Add(AutoDeleteAfter+time.Hour)); l.Eligible() {
		t.Fatalf("lifecycle = %+v, want deletion blocked", l)
	}
	if report, err := DeleteSession("id:"+s.ID, s.ID, false); err == nil || report.Deleted {
		t.Fatalf("delete = %+v %v, want refusal", report, err)
	}
	if got, err := os.ReadFile(filepath.Join(s.Repositories[0].Path, "private", "only-copy.txt")); err != nil || !strings.Contains(string(got), "only copy") {
		t.Fatalf("only copy lost: %q %v", got, err)
	}
}
