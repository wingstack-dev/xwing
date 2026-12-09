package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/ndjson"
)

const (
	pinHoldOwner        = "user"
	pinHoldKey          = "pin"
	defaultPinHoldLabel = "Pinned by user (do not archive or delete)"
)

// holdRecord is one hold with the environment it names. Status is active,
// archived, or missing for a hold left on an environment that no longer exists.
type holdRecord struct {
	Kind string `json:"kind"`
	env.Hold
	Number int    `json:"number,omitempty"`
	Name   string `json:"name,omitempty"`
	Status string `json:"status"`
	Path   string `json:"path,omitempty"`
	Result string `json:"result,omitempty"`
}

func cmdEnvHold(args []string) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		out, _, err := parseHoldFlags(args, map[string]*string{})
		if err != nil {
			return err
		}
		return printHoldHelp(out)
	}
	switch args[0] {
	case "register":
		return cmdEnvHoldRegister(args[1:])
	case "release":
		return cmdEnvHoldRelease(args[1:])
	case "list":
		return cmdEnvHoldList(args[1:])
	default:
		return fmt.Errorf("unknown hold command %q; use xwing env hold --help", args[0])
	}
}

const envHoldHelp = `Record that work outside Xwing still needs an environment.

Usage:
  xwing env hold register [--session <environment>] --owner <owner> --key <key> --label <text> [--detail <text>] [-o pretty|json|plain]
  xwing env hold release [--session <environment>] --owner <owner> --key <key> [-o pretty|json|plain]
  xwing env hold list [--session <environment>] [--owner <owner>] [-o pretty|json|plain]

Commands:
  register  Hold an environment for one owner and key
  release   Release one owner and key's hold
  list      List holds on one or every environment

An application such as an agent orchestrator registers a hold for each thread,
schedule or similar piece of work that uses an environment, and releases it
when that work ends. --owner names the application instance and --key names the
work; each takes 1-128 letters, digits and . _ : @ / + = -, starting with a
letter or digit. --label is a required line of at most 200 characters and
--detail adds up to 2000 more. Neither should carry secrets.

While any hold remains, automatic archiving and deletion skip the environment,
and env archive, close, delete and remove refuse it before changing anything,
even with --force or --discard-work. Holds never expire; release a stale one
with env hold release. A registration that arrives while the environment is
being archived or deleted waits for that to finish, then holds the archive or
fails because the environment is gone.

register and release use the enclosing environment without --session and
accept active and archived environments. Registering again updates the label
and detail and reports created, updated or unchanged; releasing reports
released or absent. --session id:<immutable-id> releases a hold left on an
environment that no longer exists. list covers every environment without
--session.

JSON output is one object per hold: kind "hold", session_id, owner, key,
label, detail, created_at, updated_at, number, name, status (active, archived
or missing), path, and result for register and release.
`

func printHoldHelp(out string) error {
	if wantJSON(out) {
		return json.NewEncoder(os.Stdout).Encode(map[string]string{"kind": "help", "text": envHoldHelp})
	}
	_, err := fmt.Fprint(os.Stdout, envHoldHelp)
	return err
}

func parseHoldFlags(args []string, values map[string]*string) (out string, help bool, err error) {
	values["o"] = &out
	rest, err := extractFlags(args, values, map[string]*bool{"help": &help, "h": &help})
	if err == nil {
		err = rejectEnvPositionals("hold", rest)
	}
	return out, help, err
}

func cmdEnvHoldRegister(args []string) error {
	var ref, owner, key, label, detail string
	out, help, err := parseHoldFlags(args, map[string]*string{"session": &ref, "owner": &owner, "key": &key, "label": &label, "detail": &detail})
	if err != nil {
		return err
	}
	if help {
		return printHoldHelp(out)
	}
	if ref, err = resolveSessionReference("hold register", ref, nil); err != nil {
		return err
	}
	hold, result, err := env.RegisterHold(ref, owner, key, label, detail)
	if err != nil {
		return err
	}
	view, err := holdView(hold, result)
	if err != nil {
		return err
	}
	return printHoldResult(view, out)
}

func cmdEnvHoldRelease(args []string) error {
	var ref, owner, key string
	out, help, err := parseHoldFlags(args, map[string]*string{"session": &ref, "owner": &owner, "key": &key})
	if err != nil {
		return err
	}
	if help {
		return printHoldHelp(out)
	}
	if ref, err = resolveSessionReference("hold release", ref, nil); err != nil {
		return err
	}
	hold, result, err := env.ReleaseHold(ref, owner, key)
	if err != nil {
		return err
	}
	view, err := holdView(hold, result)
	if err != nil {
		return err
	}
	return printHoldResult(view, out)
}

func cmdEnvHoldList(args []string) error {
	var ref, owner string
	out, help, err := parseHoldFlags(args, map[string]*string{"session": &ref, "owner": &owner})
	if err != nil {
		return err
	}
	if help {
		return printHoldHelp(out)
	}
	var holds []env.Hold
	if ref != "" {
		s, err := env.InspectDeleteSession(ref)
		if err != nil {
			return err
		}
		holds, err = env.ReadHolds(s.ID)
		if err != nil {
			return err
		}
	} else if holds, err = env.ListHolds(); err != nil {
		return err
	}
	sessions, err := holdSessions()
	if err != nil {
		return err
	}
	records := []holdRecord{}
	for _, h := range holds {
		if owner == "" || h.Owner == owner {
			records = append(records, holdRecordFor(h, sessions))
		}
	}
	if wantJSON(out) {
		return ndjson.Write(os.Stdout, records)
	}
	if len(records) == 0 {
		fmt.Println("no holds")
		return nil
	}
	for _, r := range records {
		fmt.Printf("#%03d\t%s\t%s\t%s\t%s\t%s\n", r.Number, r.Status, r.Owner, r.Key, r.Label, r.UpdatedAt)
	}
	return nil
}

// A read failure cannot establish that an environment is missing.
func holdSessions() (map[string]env.Session, error) {
	byID := map[string]env.Session{}
	active, archived, err := env.InspectAllSessions()
	if err != nil {
		return nil, fmt.Errorf("inspect environments: %w", err)
	}
	for _, s := range append(active, archived...) {
		byID[s.ID] = s
	}
	return byID, nil
}

func holdRecordFor(h env.Hold, sessions map[string]env.Session) holdRecord {
	r := holdRecord{Kind: "hold", Hold: h, Status: "missing"}
	if s, ok := sessions[h.SessionID]; ok {
		r.Number, r.Name, r.Status, r.Path = s.Number, s.Name, "active", env.SessionStoragePath(s)
		if s.Status == "archived" {
			r.Status = "archived"
		}
	}
	return r
}

func holdView(h env.Hold, result string) (holdRecord, error) {
	sessions, err := holdSessions()
	if err != nil {
		return holdRecord{}, err
	}
	r := holdRecordFor(h, sessions)
	r.Result = result
	return r, nil
}

func printHoldResult(r holdRecord, out string) error {
	if wantJSON(out) {
		return json.NewEncoder(os.Stdout).Encode(r)
	}
	switch r.Result {
	case env.HoldReleased:
		fmt.Printf("released %s %s on #%03d\n", r.Owner, r.Key, r.Number)
	case env.HoldAbsent:
		fmt.Printf("no hold by %s %s on #%03d\n", r.Owner, r.Key, r.Number)
	default:
		fmt.Printf("%s hold by %s %s on #%03d: %s\n", r.Result, r.Owner, r.Key, r.Number, r.Label)
	}
	return nil
}

const envPinHelp = `Pin an environment so automatic archiving, disk-pressure reaping, and deletion skip it.

Usage:
  xwing env pin [--session <environment>] [--reason <text>] [-o pretty|json|plain]
  xwing env unpin [--session <environment>] [-o pretty|json|plain]

Pinning registers a user hold (owner "user", key "pin") that blocks automatic
archiving, disk-pressure dehydration, gc deletion, and explicit archive/close/delete
until unpinned with xwing env unpin. Without --session, uses the enclosing environment.
`

func cmdEnvPin(args []string) error {
	var ref, reason, out string
	var help bool
	rest, err := extractFlags(args, map[string]*string{"session": &ref, "reason": &reason, "o": &out}, map[string]*bool{"help": &help, "h": &help})
	if err != nil {
		return err
	}
	if err := rejectEnvPositionals("pin", rest); err != nil {
		return err
	}
	if help {
		if wantJSON(out) {
			return json.NewEncoder(os.Stdout).Encode(map[string]string{"kind": "help", "text": envPinHelp})
		}
		_, err := fmt.Fprint(os.Stdout, envPinHelp)
		return err
	}
	if ref, err = resolveSessionReference("pin", ref, nil); err != nil {
		return err
	}
	label := strings.TrimSpace(reason)
	if label == "" {
		label = defaultPinHoldLabel
	}
	hold, result, err := env.RegisterHold(ref, pinHoldOwner, pinHoldKey, label, "")
	if err != nil {
		return err
	}
	view, err := holdView(hold, result)
	if err != nil {
		return err
	}
	if wantJSON(out) {
		return json.NewEncoder(os.Stdout).Encode(view)
	}
	if out == "plain" {
		fmt.Println(view.SessionID)
		return nil
	}
	fmt.Printf("pinned #%03d (%s): %s\n", view.Number, view.Result, view.Label)
	return nil
}

func cmdEnvUnpin(args []string) error {
	var ref, out string
	var help bool
	rest, err := extractFlags(args, map[string]*string{"session": &ref, "o": &out}, map[string]*bool{"help": &help, "h": &help})
	if err != nil {
		return err
	}
	if err := rejectEnvPositionals("unpin", rest); err != nil {
		return err
	}
	if help {
		if wantJSON(out) {
			return json.NewEncoder(os.Stdout).Encode(map[string]string{"kind": "help", "text": envPinHelp})
		}
		_, err := fmt.Fprint(os.Stdout, envPinHelp)
		return err
	}
	if ref, err = resolveSessionReference("unpin", ref, nil); err != nil {
		return err
	}
	hold, result, err := env.ReleaseHold(ref, pinHoldOwner, pinHoldKey)
	if err != nil {
		return err
	}
	view, err := holdView(hold, result)
	if err != nil {
		return err
	}
	if wantJSON(out) {
		return json.NewEncoder(os.Stdout).Encode(view)
	}
	if out == "plain" {
		fmt.Println(view.SessionID)
		return nil
	}
	if view.Result == env.HoldAbsent {
		fmt.Printf("#%03d is not pinned\n", view.Number)
		return nil
	}
	fmt.Printf("unpinned #%03d\n", view.Number)
	return nil
}
