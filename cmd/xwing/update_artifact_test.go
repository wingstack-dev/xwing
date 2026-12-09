package main

import (
	"bytes"
	"debug/buildinfo"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpdateArtifactDoesNotTreatModuleVersionAsCLIVersion(t *testing.T) {
	source, _ := versionFixture(t)
	main := filepath.Join(source, "cmd", "xwing", "main.go")
	if err := os.MkdirAll(filepath.Dir(main), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(main, []byte("package main\nimport \"fmt\"\nfunc main(){fmt.Print(\"1.2.3\")}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	versionFixtureGit(t, source, "add", ".")
	versionFixtureGit(t, source, "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false", "commit", "-qm", "fixture CLI")
	binary := filepath.Join(t.TempDir(), "xwing")
	command := exec.Command("go", "build", "-o", binary, "./cmd/xwing")
	command.Dir = source
	command.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=")
	if out, err := command.CombinedOutput(); err != nil {
		t.Fatalf("native fixture build: %v %s", err, out)
	}
	metadata, err := buildinfo.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(metadata.Main.Version, "v0.0.0-") {
		t.Skipf("toolchain does not stamp local module pseudo-versions: %q", metadata.Main.Version)
	}
	identity, missing, reason := readUpdateArtifact(binary)
	if missing || reason != "" || identity.Revision == "" {
		t.Fatalf("artifact identity unavailable: %+v %t %s", identity, missing, reason)
	}
	if identity.Version != "" {
		t.Fatalf("module version was reported as CLI version: %+v", identity)
	}
	var card bytes.Buffer
	if err = writeUpdateCheckCard(&card, updateCheckReport{Tool: "xwing", Installed: identity}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(card.String(), metadata.Main.Version) || !strings.Contains(card.String(), identity.Revision) {
		t.Fatalf("card used module version: %s", card.String())
	}
	output, err := exec.Command(binary).Output()
	if err != nil || string(output) != "1.2.3" {
		t.Fatalf("fixture CLI version: %s %v", output, err)
	}
}

func TestArtifactStampAcrossReadBoundaries(t *testing.T) {
	stamp := "xwing-build-identity:" + strings.Repeat("a", 64) + ":true:end"
	for _, padding := range []int{0, 65500, 65600} {
		input := strings.Repeat("x", padding) + stamp + strings.Repeat("y", 100)
		got, err := readArtifactStamp(strings.NewReader(input))
		if err != nil || got != stamp {
			t.Fatalf("padding %d: %q %v", padding, got, err)
		}
	}
	if _, err := readArtifactStamp(strings.NewReader(stamp + strings.Replace(stamp, ":true:", ":false:", 1))); err == nil {
		t.Fatal("conflicting identities accepted")
	}
}
