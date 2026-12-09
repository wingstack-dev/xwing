package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/handoff"
	"github.com/wingstack-dev/xwing/internal/ndjson"
)

func cmdHandoff(args []string) error {
	if len(args) == 0 || helpRequested(args[:1]) {
		handoffUsage(os.Stdout)
		return nil
	}
	switch args[0] {
	case "path":
		return cmdHandoffPath(args[1:])
	case "attach":
		return cmdHandoffAttach(args[1:])
	case "create":
		return cmdHandoffCreate(args[1:])
	case "list", "ls":
		return cmdHandoffList(args[1:])
	case "show":
		return cmdHandoffShow(args[1:])
	case "accept":
		return cmdHandoffDispose(args[1:], "accepted")
	case "reject":
		return cmdHandoffDispose(args[1:], "rejected")
	case "supersede":
		return cmdHandoffSupersede(args[1:])
	default:
		handoffUsage(os.Stdout)
		return fmt.Errorf("unknown handoff command %q", args[0])
	}
}

func handoffUsage(w io.Writer) {
	fmt.Fprint(w, `Create and inspect durable, provider-neutral session handoffs.

Usage:
  xwing env handoff <command> [flags]

Commands:
  path        Print the private session exchange directory
  attach      Copy an attachment into the exchange
  create      Create an immutable envelope from a JSON request
  list        List envelopes and any disposition receipts
  show        Show one envelope and its receipt
  accept      Record an acceptance receipt
  reject      Record a rejection receipt with a reason
  supersede   Create a replacement and record a supersession receipt

Pass --session <id|name|ticket> or run inside an Xwing environment.
Use "xwing env handoff <command> --help" for command flags.
`)
}

func cmdHandoffPath(args []string) error {
	if helpRequested(args) {
		fmt.Print("Usage:\n  xwing env handoff path [--session <ref>] [-o pretty|json|plain]\n")
		return nil
	}
	sessionRef, out, rest, err := parseHandoffCommon(args)
	if err != nil {
		return err
	}
	if err := rejectHandoffPositionals("path", rest); err != nil {
		return err
	}
	session, err := resolveHandoffSession(sessionRef)
	if err != nil {
		return err
	}
	root, err := handoff.Ensure(session.ID)
	if err != nil {
		return err
	}
	if wantJSON(out) {
		return json.NewEncoder(os.Stdout).Encode(map[string]string{"session_id": session.ID, "path": root})
	}
	fmt.Println(root)
	return nil
}

func cmdHandoffAttach(args []string) error {
	if helpRequested(args) {
		fmt.Print("Usage:\n  xwing env handoff attach [--session <ref>] --file <path> [--name <name>] [-o pretty|json|plain]\n")
		return nil
	}
	var sessionRef, source, name, out string
	rest, err := extractFlags(args, map[string]*string{"session": &sessionRef, "file": &source, "name": &name, "o": &out}, nil)
	if err != nil {
		return err
	}
	if err := rejectHandoffPositionals("attach", rest); err != nil {
		return err
	}
	if strings.TrimSpace(source) == "" {
		return fmt.Errorf("attach needs --file <path>")
	}
	session, err := resolveHandoffSession(sessionRef)
	if err != nil {
		return err
	}
	ref, err := handoff.AddArtifact(session.ID, source, name)
	if err != nil {
		return err
	}
	return printHandoffValue(ref, out, func() { fmt.Printf("attached %s\n", ref.Path) }, func() { fmt.Println(ref.Path) })
}

func cmdHandoffCreate(args []string) error {
	if helpRequested(args) {
		fmt.Print("Usage:\n  xwing env handoff create [--session <ref>] --request-file <path|-> [-o pretty|json|plain]\n")
		return nil
	}
	var sessionRef, requestPath, out string
	rest, err := extractFlags(args, map[string]*string{"session": &sessionRef, "request-file": &requestPath, "o": &out}, nil)
	if err != nil {
		return err
	}
	if err := rejectHandoffPositionals("create", rest); err != nil {
		return err
	}
	request, err := readHandoffRequest(requestPath)
	if err != nil {
		return err
	}
	request = addAmbientVerification(request)
	session, err := resolveHandoffSession(sessionRef)
	if err != nil {
		return err
	}
	envelope, err := handoff.Create(session, request)
	if err != nil {
		return err
	}
	return printHandoffValue(envelope, out, func() {
		fmt.Printf("created %s for %s\n", envelope.ID, envelope.IntendedRole)
	}, func() { fmt.Println(envelope.ID) })
}

func cmdHandoffList(args []string) error {
	if helpRequested(args) {
		fmt.Print("Usage:\n  xwing env handoff list [--session <ref>] [-o pretty|json|plain]\n")
		return nil
	}
	sessionRef, out, rest, err := parseHandoffCommon(args)
	if err != nil {
		return err
	}
	if err := rejectHandoffPositionals("list", rest); err != nil {
		return err
	}
	session, err := resolveHandoffSession(sessionRef)
	if err != nil {
		return err
	}
	summaries, err := handoff.List(session.ID)
	if err != nil {
		return err
	}
	if wantJSON(out) {
		return ndjson.Write(os.Stdout, summaries)
	}
	return printHandoffValue(summaries, out, func() {
		if len(summaries) == 0 {
			fmt.Println("no handoffs")
			return
		}
		for _, summary := range summaries {
			status := "open"
			if summary.Receipt != nil {
				status = summary.Receipt.Disposition
			}
			fmt.Printf("%s\t%s\t%s\t%s\n", summary.Envelope.ID, status, summary.Envelope.IntendedRole, summary.Envelope.Objective)
		}
	}, func() {
		for _, summary := range summaries {
			fmt.Println(summary.Envelope.ID)
		}
	})
}

func cmdHandoffShow(args []string) error {
	if helpRequested(args) {
		fmt.Print("Usage:\n  xwing env handoff show [--session <ref>] --id <handoff-id> [-o pretty|json|plain]\n")
		return nil
	}
	var sessionRef, id, out string
	rest, err := extractFlags(args, map[string]*string{"session": &sessionRef, "id": &id, "o": &out}, nil)
	if err != nil {
		return err
	}
	if err := rejectHandoffPositionals("show", rest); err != nil {
		return err
	}
	if strings.TrimSpace(id) == "" {
		return fmt.Errorf("show needs --id <handoff-id>")
	}
	session, err := resolveHandoffSession(sessionRef)
	if err != nil {
		return err
	}
	summary, err := handoff.Show(session.ID, id)
	if err != nil {
		return err
	}
	return printHandoffValue(summary, out, func() {
		fmt.Printf("%s -> %s\n%s\n\nNext: %s\n", summary.Envelope.Sender, summary.Envelope.IntendedRole, summary.Envelope.MessageForNextAgent, summary.Envelope.RecommendedNextAction)
		if summary.Receipt != nil {
			fmt.Printf("Disposition: %s by %s\n", summary.Receipt.Disposition, summary.Receipt.Actor)
		}
	}, func() { fmt.Println(summary.Envelope.ID) })
}

func cmdHandoffDispose(args []string, disposition string) error {
	if helpRequested(args) {
		fmt.Printf("Usage:\n  xwing env handoff %s [--session <ref>] --id <handoff-id> [--reason <text>] [-o pretty|json|plain]\n", strings.TrimSuffix(disposition, "ed"))
		return nil
	}
	var sessionRef, id, reason, out string
	rest, err := extractFlags(args, map[string]*string{"session": &sessionRef, "id": &id, "reason": &reason, "o": &out}, nil)
	if err != nil {
		return err
	}
	if err := rejectHandoffPositionals(disposition, rest); err != nil {
		return err
	}
	if strings.TrimSpace(id) == "" {
		return fmt.Errorf("%s needs --id <handoff-id>", disposition)
	}
	session, err := resolveHandoffSession(sessionRef)
	if err != nil {
		return err
	}
	receipt, err := handoff.Dispose(session.ID, id, disposition, reason)
	if err != nil {
		return err
	}
	return printHandoffValue(receipt, out, func() { fmt.Printf("%s %s\n", disposition, id) }, func() { fmt.Println(receipt.ID) })
}

func cmdHandoffSupersede(args []string) error {
	if helpRequested(args) {
		fmt.Print("Usage:\n  xwing env handoff supersede [--session <ref>] --id <handoff-id> --request-file <path|-> --reason <text> [-o pretty|json|plain]\n")
		return nil
	}
	var sessionRef, id, requestPath, reason, out string
	rest, err := extractFlags(args, map[string]*string{"session": &sessionRef, "id": &id, "request-file": &requestPath, "reason": &reason, "o": &out}, nil)
	if err != nil {
		return err
	}
	if err := rejectHandoffPositionals("supersede", rest); err != nil {
		return err
	}
	if strings.TrimSpace(id) == "" {
		return fmt.Errorf("supersede needs --id <handoff-id>")
	}
	request, err := readHandoffRequest(requestPath)
	if err != nil {
		return err
	}
	request = addAmbientVerification(request)
	session, err := resolveHandoffSession(sessionRef)
	if err != nil {
		return err
	}
	replacement, receipt, err := handoff.Supersede(session, id, request, reason)
	if err != nil {
		return err
	}
	value := struct {
		Envelope handoff.Envelope `json:"envelope"`
		Receipt  handoff.Receipt  `json:"receipt"`
	}{replacement, receipt}
	return printHandoffValue(value, out, func() { fmt.Printf("superseded %s with %s\n", id, replacement.ID) }, func() { fmt.Println(replacement.ID) })
}

func parseHandoffCommon(args []string) (string, string, []string, error) {
	var sessionRef, out string
	rest, err := extractFlags(args, map[string]*string{"session": &sessionRef, "o": &out}, nil)
	if err != nil {
		return "", "", nil, err
	}
	return sessionRef, out, rest, nil
}

func resolveHandoffSession(ref string) (env.Session, error) {
	var session env.Session
	var err error
	if strings.TrimSpace(ref) == "" || ref == "current" {
		session, err = env.SessionForPath(".")
	} else {
		session, err = env.FindSession(ref)
	}
	if err != nil {
		return env.Session{}, err
	}
	return env.StatusSession("id:" + session.ID)
}

func readHandoffRequest(path string) (handoff.Request, error) {
	if strings.TrimSpace(path) == "" {
		return handoff.Request{}, fmt.Errorf("handoff needs --request-file <path|->")
	}
	var source io.Reader
	var file *os.File
	if path == "-" {
		source = os.Stdin
	} else {
		var err error
		file, err = os.Open(path)
		if err != nil {
			return handoff.Request{}, fmt.Errorf("open handoff request: %w", err)
		}
		defer file.Close()
		source = file
	}
	data, err := io.ReadAll(io.LimitReader(source, (1<<20)+1))
	if err != nil {
		return handoff.Request{}, fmt.Errorf("read handoff request: %w", err)
	}
	if len(data) > 1<<20 {
		return handoff.Request{}, fmt.Errorf("handoff request exceeds 1 MiB")
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	var request handoff.Request
	if err := decoder.Decode(&request); err != nil {
		return handoff.Request{}, fmt.Errorf("decode handoff request: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return handoff.Request{}, fmt.Errorf("handoff request must contain one JSON object")
	}
	return request, nil
}

func addAmbientVerification(request handoff.Request) handoff.Request {
	runID := strings.TrimSpace(os.Getenv("SPARKWING_RUN_ID"))
	if runID == "" {
		return request
	}
	reference := runID
	if nodeID := strings.TrimSpace(os.Getenv("SPARKWING_NODE_ID")); nodeID != "" {
		reference += "/" + nodeID
	}
	for _, existing := range request.VerificationReferences {
		if strings.EqualFold(strings.TrimSpace(existing.System), "sparkwing") && strings.TrimSpace(existing.Reference) == reference {
			return request
		}
	}
	request.VerificationReferences = append(request.VerificationReferences, handoff.VerificationReference{System: "sparkwing", Reference: reference})
	return request
}

func printHandoffValue(value any, out string, pretty, plain func()) error {
	if wantJSON(out) {
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		return encoder.Encode(value)
	}
	if outMode(out) == "plain" {
		plain()
		return nil
	}
	pretty()
	return nil
}

func rejectHandoffPositionals(command string, rest []string) error {
	if len(rest) > 0 {
		return fmt.Errorf("handoff %s takes no positional arguments, got %q", command, rest[0])
	}
	return nil
}
