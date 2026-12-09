package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/wingstack-dev/xwing/internal/env"
)

func cmdEvidence(args []string) error {
	if len(args) == 0 || helpRequested(args[:1]) {
		evidenceUsage(os.Stdout)
		return nil
	}
	switch args[0] {
	case "path":
		return cmdEvidencePath(args[1:])
	default:
		evidenceUsage(os.Stdout)
		return fmt.Errorf("unknown evidence command %q", args[0])
	}
}

func evidenceUsage(w io.Writer) {
	fmt.Fprint(w, `Inspect consolidated work evidence paths under ~/.xwing/evidence.

Usage:
  xwing env evidence <command> [flags]

Commands:
  path        Print the environment-owned or project evidence directory

Environment-owned evidence lives at ~/.xwing/evidence/envs/<session-id> (also
symlinked at <env>/.evidence). Cross-environment, release, benchmark, and
Sparkwing project evidence lives at ~/.xwing/evidence/projects/<project>[/<work>].

Pass --session <id|name|ticket> (or run inside an Xwing environment) for
environment-owned evidence, or --project <name> [--work <subpath>] for project
evidence.
Use "xwing env evidence <command> --help" for command flags.
`)
}

func cmdEvidencePath(args []string) error {
	if helpRequested(args) {
		fmt.Print(`Usage:
  xwing env evidence path [--session <ref>] [-o pretty|json|plain]
  xwing env evidence path --project <name> [--work <subpath>] [-o pretty|json|plain]
`)
		return nil
	}
	var sessionRef, project, work, out string
	rest, err := extractFlags(args, map[string]*string{
		"session": &sessionRef,
		"project": &project,
		"work":    &work,
		"o":       &out,
	}, nil)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return fmt.Errorf("evidence path takes no positional arguments, got %q", rest[0])
	}
	project = strings.TrimSpace(project)
	work = strings.TrimSpace(work)
	if work != "" && project == "" {
		return fmt.Errorf("--work requires --project")
	}
	if project != "" {
		if strings.TrimSpace(sessionRef) != "" {
			return fmt.Errorf("--project and --session cannot be combined")
		}
		dir, err := env.EnsureProjectEvidence(project, work)
		if err != nil {
			return err
		}
		if wantJSON(out) {
			payload := map[string]string{"project": project, "path": dir}
			if work != "" {
				payload["work"] = work
			}
			return json.NewEncoder(os.Stdout).Encode(payload)
		}
		fmt.Println(dir)
		return nil
	}
	session, err := resolveEvidenceSession(sessionRef)
	if err != nil {
		return err
	}
	var root string
	if session.Status == "archived" {
		root, err = env.InspectSessionEvidencePath(session.ID)
		if err != nil {
			return err
		}
	} else {
		sessionDir := env.SessionPath(session.ID)
		if info, statErr := os.Stat(sessionDir); statErr == nil && info.IsDir() {
			root, err = env.EnsureSessionEvidenceLink(sessionDir, session.ID)
		} else {
			root, err = env.EnsureSessionEvidence(session.ID)
		}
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

func resolveEvidenceSession(ref string) (env.Session, error) {
	if strings.TrimSpace(ref) == "" || ref == "current" {
		return env.SessionForPath(".")
	}
	if session, err := env.FindSession(ref); err == nil {
		return session, nil
	}
	return env.InspectDeleteSession(ref)
}
