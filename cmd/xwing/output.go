package main

import (
	"fmt"
	"os"
	"strings"

	"golang.org/x/term"
)

// isTerminal asks the kernel whether the descriptor is a tty. A character-device
// test would accept /dev/null, which agents and batch jobs routinely attach to
// stdin, and every interactive prompt guarded by it would still run.
func isTerminal(f *os.File) bool {
	return term.IsTerminal(int(f.Fd()))
}

// resolveMode maps -o onto pretty, json, or plain and rejects anything else by
// name, so a typo fails loudly. Empty detects the audience: pretty on a terminal,
// JSON when piped. "human" is an undocumented alias for pretty.
func resolveMode(explicit string) (string, error) {
	switch strings.ToLower(explicit) {
	case "pretty", "json", "plain":
		return strings.ToLower(explicit), nil
	case "human":
		return "pretty", nil
	case "":
		if isTerminal(os.Stdout) {
			return "pretty", nil
		}
		return "json", nil
	default:
		return "", unknownModeError(explicit)
	}
}

// resolveExplicitMode parts from resolveMode on the empty string alone: written
// out, `-o ""` is a value and not an absent flag, so `-o "$FMT"` with FMT unset
// fails here rather than quietly picking a shape from the audience.
func resolveExplicitMode(written string) (string, error) {
	if written == "" {
		return "", unknownModeError(written)
	}
	return resolveMode(written)
}

// unknownModeError names the canon in one place, so the empty value an unset
// variable expands to is rejected in the same words as any other typo.
func unknownModeError(v string) error {
	return fmt.Errorf("unknown output format %q; valid formats: pretty, json, plain", v)
}

// outMode lands on pretty for a value that never went through the parser, rather
// than rendering as something nobody asked for.
func outMode(explicit string) string {
	mode, err := resolveMode(explicit)
	if err != nil {
		return "pretty"
	}
	return mode
}

func wantJSON(explicit string) bool {
	return outMode(explicit) == "json"
}
