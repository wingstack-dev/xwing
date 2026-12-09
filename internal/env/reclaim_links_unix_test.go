//go:build unix

package env

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTrimStorageCountsInodesOnceAndKeepsLinkedRetainedBytes(t *testing.T) {
	for _, retained := range []bool{false, true} {
		t.Run(fmt.Sprint(retained), func(t *testing.T) {
			t.Setenv("XWING_HOME", t.TempDir())
			session, _, err := CreateSession("links", "", FreshnessOff, PublishedDeny)
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now().Add(8 * 24 * time.Hour)
			base, err := TrimStorage(now, 1<<60, 0, 24*time.Hour, false)
			if err != nil {
				t.Fatal(err)
			}
			root := SessionExchangePath(session.ID)
			original := filepath.Join(root, "a")
			writeFile(t, original, strings.Repeat("x", 5000))
			if err := os.Link(original, filepath.Join(root, "b")); err != nil {
				t.Fatal(err)
			}
			if retained {
				keep := filepath.Join(SessionPath(session.ID), "keep")
				if err := os.MkdirAll(filepath.Dir(keep), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Link(original, keep); err != nil {
					t.Fatal(err)
				}
			}
			writeFile(t, filepath.Join(root, "c"), strings.Repeat("x", 1000))
			linked, single := allocated(t, original), allocated(t, filepath.Join(root, "c"))
			trim, err := TrimStorage(now, base.Before+linked+single-1, base.Before, 24*time.Hour, false)
			wantAfter := base.Before
			if retained {
				wantAfter += linked
			}
			if err != nil || trim.Before != base.Before+linked+single || trim.After != wantAfter || trim.Removed != 3 {
				t.Fatalf("linked storage trim = %+v, %v; base %d, want after %d", trim, err, base.Before, wantAfter)
			}
		})
	}
}

func TestReclaimCountsHardlinkedFilesOnlyWhenEveryLinkIsReclaimed(t *testing.T) {
	cases := []struct {
		name string
		link func(web string) string
		want int64
	}{
		{"both links in one item", func(web string) string { return filepath.Join(web, "dist", "copy.js") }, 4096},
		{"links split across items", func(web string) string { return filepath.Join(web, ".next", "copy.js") }, 4096},
		{"one link outside reclaimed storage", func(web string) string { return filepath.Join(web, "store.js") }, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, result := reclaimRepo(t)
			web := filepath.Join(result.Path, "web")
			for _, dir := range []string{"dist", ".next"} {
				if err := os.MkdirAll(filepath.Join(web, dir), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			original := filepath.Join(web, "dist", "bundle.js")
			writeFile(t, original, strings.Repeat("x", 4096))
			if err := os.Link(original, tc.link(web)); err != nil {
				t.Fatal(err)
			}

			report, err := ReclaimableItems(ReclaimOptions{Now: time.Now(), Idle: 0})
			if err != nil {
				t.Fatal(err)
			}
			if tc.want != 0 {
				tc.want = allocated(t, original)
			}
			if report.Bytes != tc.want {
				t.Fatalf("report bytes = %d, want %d; items = %+v", report.Bytes, tc.want, report.Items)
			}
		})
	}
}
