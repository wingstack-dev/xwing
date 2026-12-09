package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveModeMapsTheOutputCanon(t *testing.T) {
	cases := map[string]string{
		"pretty": "pretty",
		"json":   "json",
		"plain":  "plain",
		"PLAIN":  "plain",
		"human":  "pretty",
		"Human":  "pretty",
		// safety: tests do not run on a TTY, so detection lands on JSON.
		"": "json",
	}
	for in, want := range cases {
		got, err := resolveMode(in)
		if err != nil {
			t.Errorf("resolveMode(%q): %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("resolveMode(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestResolveModeRejectsAnUnknownFormatByName(t *testing.T) {
	_, err := resolveMode("yaml")
	if err == nil {
		t.Fatal("an unknown format must be an error")
	}
	for _, want := range []string{"yaml", "pretty", "json", "plain"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error should name %q: %v", want, err)
		}
	}
}

func TestWantJSONOnlyForTheJSONMode(t *testing.T) {
	if !wantJSON("json") {
		t.Error("json must want JSON")
	}
	for _, mode := range []string{"pretty", "plain", "human"} {
		if wantJSON(mode) {
			t.Errorf("%q must not want JSON", mode)
		}
	}
}

func TestExtractFlagsRejectsAnUnknownOutputFormat(t *testing.T) {
	var out string
	_, err := extractFlags([]string{"-o", "bogus"}, map[string]*string{"o": &out}, nil)
	if err == nil {
		t.Fatal("-o bogus must be rejected at parse time, not rendered")
	}
	if !strings.Contains(err.Error(), "pretty") || !strings.Contains(err.Error(), "plain") {
		t.Errorf("error should name the valid formats: %v", err)
	}
}

func TestExtractFlagsRejectsAnExplicitlyEmptyOutputFormat(t *testing.T) {
	// safety: `-o "$FMT"` with FMT unset reaches the parser as an empty value; detecting the
	// audience there would switch shape on a caller that asked for one.
	for _, args := range [][]string{{"-o", ""}, {"--o="}, {"-o="}} {
		var out string
		_, err := extractFlags(args, map[string]*string{"o": &out}, nil)
		if err == nil {
			t.Errorf("%q must be rejected, got mode %q", args, out)
			continue
		}
		if !strings.Contains(err.Error(), "pretty") || !strings.Contains(err.Error(), "plain") {
			t.Errorf("%q: error should name the valid formats: %v", args, err)
		}
	}
}

func TestExtractFlagsLeavesAnAbsentOutputFlagToDetection(t *testing.T) {
	// safety: the empty string still has to survive when nobody wrote -o at all: that is what
	// tells the renderer to read the audience.
	var out string
	if _, err := extractFlags([]string{"list"}, map[string]*string{"o": &out}, nil); err != nil {
		t.Fatalf("an absent -o must not be an error: %v", err)
	}
	if out != "" {
		t.Errorf("absent -o = %q, want the empty detect-the-audience value", out)
	}
}

func TestExtractFlagsCanonicalizesTheOutputAlias(t *testing.T) {
	var out string
	if _, err := extractFlags([]string{"-o", "human"}, map[string]*string{"o": &out}, nil); err != nil {
		t.Fatalf("-o human must still work: %v", err)
	}
	if out != "pretty" {
		t.Errorf("-o human = %q, want pretty", out)
	}
}

// Reads the command sources rather than each help string, so a command added later
// cannot document a mode set resolveMode does not accept.
func TestHelpTextAdvertisesTheOutputCanon(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		body, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(body), "\n") {
			// safety: a flag description names the mode set; so does a Usage line that enumerates
			// values. A bare `[-o json]` claims nothing, so it is left alone.
			if !strings.Contains(line, "output format:") && !enumeratesOutputValues(line) {
				continue
			}
			found++
			if !strings.Contains(line, "pretty|json|plain") {
				t.Errorf("%s:%d documents a non-canon mode set: %s", f, i+1, strings.TrimSpace(line))
			}
			if strings.Contains(line, "human") {
				t.Errorf("%s:%d advertises the hidden alias: %s", f, i+1, strings.TrimSpace(line))
			}
		}
	}
	if found == 0 {
		t.Fatal("no help text documents an output format; the scan is looking for the wrong string")
	}
}

func enumeratesOutputValues(line string) bool {
	const marker = "[-o "
	i := strings.Index(line, marker)
	if i < 0 {
		return false
	}
	rest := line[i+len(marker):]
	end := strings.IndexByte(rest, ']')
	if end < 0 {
		return false
	}
	return strings.Contains(rest[:end], "|")
}
