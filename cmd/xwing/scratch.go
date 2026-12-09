package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/wingstack-dev/xwing/internal/env"
)

func cmdScratch(args []string) error {
	if len(args) == 0 || helpRequested(args[:1]) {
		scratchUsage(os.Stdout)
		return nil
	}
	switch args[0] {
	case "path":
		return cmdScratchPath(args[1:])
	default:
		scratchUsage(os.Stdout)
		return fmt.Errorf("unknown scratch command %q", args[0])
	}
}

func scratchUsage(w io.Writer) {
	fmt.Fprint(w, `Inspect per-environment scratch directories (<env>/.scratch).

Usage:
  xwing env scratch <command> [flags]

Commands:
  path        Print the per-environment scratch directory

Per-environment scratch lives at <env>/.scratch inside each environment root
for one-off scripts, probes, and temporary files. It stays intact across
archive and restore and is deleted only when the environment is permanently
deleted or removed.

Pass --session <id|name|ticket> or run inside an Xwing environment.
Use "xwing env scratch <command> --help" for command flags.
`)
}

func cmdScratchPath(args []string) error {
	if helpRequested(args) {
		fmt.Print("Usage:\n  xwing env scratch path [--session <ref>] [-o pretty|json|plain]\n")
		return nil
	}
	var sessionRef, out string
	rest, err := extractFlags(args, map[string]*string{"session": &sessionRef, "o": &out}, nil)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return fmt.Errorf("scratch path takes no positional arguments, got %q", rest[0])
	}
	session, err := resolveEvidenceSession(sessionRef)
	if err != nil {
		return err
	}
	storageRoot := env.SessionStoragePath(session)
	var root string
	if session.Status == "archived" {
		root, err = env.InspectSessionScratch(storageRoot)
		if err != nil {
			return err
		}
	} else {
		root, err = env.EnsureSessionScratch(storageRoot)
		if err != nil {
			return err
		}
	}
	if wantJSON(out) {
		return json.NewEncoder(os.Stdout).Encode(map[string]string{"session_id": session.ID, "path": root})
	}
	fmt.Println(root)
	return nil
}
