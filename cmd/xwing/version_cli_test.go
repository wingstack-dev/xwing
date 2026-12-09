package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestVersionBinaryFlagsAndOutput(t *testing.T) {
	bin := buildXwing(t)
	for _, args := range [][]string{
		{"version"},
		{"version", "-o=json"},
		{"version", "--output=json"},
		{"-o", "json", "version"},
		{"--output=json", "version"},
		{"version", "--output", "json"},
		{"--output", "json", "version"},
	} {
		out, stderr, code := runXwing(t, bin, args...)
		if code != 0 || stderr != "" {
			t.Fatalf("%v: code=%d stderr=%s", args, code, stderr)
		}
		var got versionReport
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("%v: %v: %s", args, err, out)
		}
		if got.Tool != "xwing" || got.Executable != bin || strings.Count(out, "\n") != 1 {
			t.Fatalf("invalid report: %+v", got)
		}
	}
	for _, mode := range []string{"plain", "pretty"} {
		out, stderr, code := runXwing(t, bin, "version", "--output", mode)
		if code != 0 || stderr != "" || !strings.HasPrefix(out, "xwing ") {
			t.Fatalf("%s: %d %q %q", mode, code, out, stderr)
		}
	}
	for _, args := range [][]string{
		{"version", "--output="},
		{"version", "-o", "human"},
		{"version", "-o", "yaml", "--help"},
		{"--output=bad", "version", "--help"},
		{"version", "--output"},
		{"version", "--bogus"},
		{"version", "--check"},
		{"version", "--check", "--dir="},
		{"version", "extra"},
	} {
		out, stderr, code := runXwing(t, bin, args...)
		if code == 0 || out != "" || stderr == "" {
			t.Fatalf("invalid %v: %d %q %q", args, code, out, stderr)
		}
	}
	out, stderr, code := runXwing(t, bin, "--output=json", "version", "--help")
	var help struct {
		Kind string
		Text string
	}
	if code != 0 || stderr != "" || json.Unmarshal([]byte(out), &help) != nil || help.Kind != "help" || !strings.Contains(help.Text, "--check") {
		t.Fatalf("help: %d %s %s", code, out, stderr)
	}
}

func TestVersionNullDestinationIsStructured(t *testing.T) {
	destination, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer destination.Close()
	previous := os.Stdout
	os.Stdout = destination
	defer func() { os.Stdout = previous }()
	if got := defaultVersionMode(); got != "json" {
		t.Fatalf("redirected character device selected %q", got)
	}
}
