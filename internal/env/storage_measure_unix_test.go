//go:build unix

package env

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReclaimCountsAllocatedBlocksRatherThanFileLength(t *testing.T) {
	t.Setenv("XWING_HOME", t.TempDir())
	session, _, err := CreateSession("sparse", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	scratch := filepath.Join(SessionExchangePath(session.ID), "private-home")
	if err := os.MkdirAll(scratch, 0o700); err != nil {
		t.Fatal(err)
	}
	sparse, err := os.Create(filepath.Join(scratch, "disk.img"))
	if err != nil {
		t.Fatal(err)
	}
	err = sparse.Truncate(1 << 30)
	sparse.Close()
	if err != nil {
		t.Fatal(err)
	}
	report, err := ReclaimableItems(ReclaimOptions{Now: time.Now()})
	if err != nil || len(report.Items) != 1 {
		t.Fatalf("report = %+v, %v", report, err)
	}
	if got, want := report.Items[0].Bytes, allocated(t, filepath.Join(scratch, "disk.img")); got != want || got >= 1<<30 {
		t.Fatalf("sparse scratch = %d bytes, want its %d allocated bytes", got, want)
	}
}

func TestReclaimCountsAPnpmVirtualStoreSharingItsStoreDeviceAsShared(t *testing.T) {
	yamlManifest := func(store string) string { return "storeDir: " + store + "\nvirtualStoreDir: .pnpm\n" }
	jsonManifest := func(store string) string {
		return `{"hoistedDependencies":{"` + strings.Repeat("p", 2000) + `":{}},"storeDir":"` + store + `","virtualStoreDir":".pnpm"}`
	}
	for _, tc := range []struct {
		name     string
		store    func(t *testing.T) string
		manifest func(string) string
		shared   bool
	}{
		{"store on the same device", func(t *testing.T) string { return t.TempDir() }, yamlManifest, true},
		{"JSON manifest with keys past the YAML limit", func(t *testing.T) string { return t.TempDir() }, jsonManifest, true},
		{"store missing", func(t *testing.T) string { return filepath.Join(t.TempDir(), "gone") }, yamlManifest, false},
		{"relative store path", func(*testing.T) string { return "store" }, yamlManifest, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XWING_HOME", t.TempDir())
			session, _, err := CreateSession("pnpm", "", FreshnessOff, PublishedDeny)
			if err != nil {
				t.Fatal(err)
			}
			modules := filepath.Join(SessionExchangePath(session.ID), "install", "node_modules")
			manifest := filepath.Join(modules, ".modules.yaml")
			own := filepath.Join(modules, ".bin", "tool")
			cloned := filepath.Join(modules, ".pnpm", "left-pad@1.0.0", "node_modules", "left-pad", "index.js")
			writeTree(t, manifest, tc.manifest(tc.store(t)))
			writeTree(t, own, strings.Repeat("b", 3000))
			writeTree(t, cloned, strings.Repeat("c", 64<<10))
			report, err := ReclaimableItems(ReclaimOptions{Now: time.Now()})
			if err != nil || len(report.Items) != 1 {
				t.Fatalf("report = %+v, %v", report, err)
			}
			want := allocated(t, manifest, own)
			if !tc.shared {
				want += allocated(t, cloned)
			}
			if got := report.Items[0].Bytes; got != want {
				t.Fatalf("install = %d bytes, want %d (virtual store shared: %v)", got, want, tc.shared)
			}
		})
	}
}

func TestReclaimKeepsAPnpmInstallWithAFreshFileInItsSharedStore(t *testing.T) {
	t.Setenv("XWING_HOME", t.TempDir())
	session, _, err := CreateSession("pnpm-fresh", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	install := filepath.Join(SessionExchangePath(session.ID), "install")
	modules := filepath.Join(install, "node_modules")
	writeTree(t, filepath.Join(modules, ".modules.yaml"), "storeDir: "+t.TempDir()+"\nvirtualStoreDir: .pnpm\n")
	fresh := filepath.Join(modules, ".pnpm", "pkg@1.0.0", "node_modules", "pkg", "index.js")
	writeTree(t, fresh, "built\n")
	now := time.Now()
	ageTree(t, install, now.Add(-72*time.Hour))
	if err := os.Chtimes(fresh, now, now); err != nil {
		t.Fatal(err)
	}
	report, err := ReclaimableItems(ReclaimOptions{Now: now, OlderThan: 24 * time.Hour})
	if err != nil || len(report.Items) != 0 {
		t.Fatalf("report = %+v, %v; want the freshly written install kept", report.Items, err)
	}
}
