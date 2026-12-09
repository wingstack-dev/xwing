package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/gitenv"
	"github.com/wingstack-dev/xwing/internal/handoff"
)

func TestHandoffCLIExchangesEnvelopeAndReceipt(t *testing.T) {
	bin := buildXwing(t)
	home := filepath.Join(t.TempDir(), "xwing-home")
	sourceDir := t.TempDir()
	run := func(args ...string) []byte {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Env = append(gitenv.Environ(), "XWING_HOME="+home, "XWING_SOURCE_DIR="+sourceDir, "BITWING_AGENT=claude-reviewer", "SPARKWING_RUN_ID=run-live", "SPARKWING_NODE_ID=gate")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("xwing %v: %v\n%s", args, err, out)
		}
		return out
	}

	var created struct {
		Session env.Session `json:"session"`
	}
	if err := json.Unmarshal(run("env", "create", "--name", "handoff-test", "-o", "json"), &created); err != nil {
		t.Fatal(err)
	}
	if created.Session.ExchangePath == "" {
		t.Fatal("session JSON omitted exchange_path")
	}
	var pathResult map[string]string
	if err := json.Unmarshal(run("env", "handoff", "path", "--session", "handoff-test", "-o", "json"), &pathResult); err != nil {
		t.Fatal(err)
	}
	if pathResult["path"] != created.Session.ExchangePath {
		t.Fatalf("handoff path = %q, want %q", pathResult["path"], created.Session.ExchangePath)
	}
	attachmentSource := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(attachmentSource, []byte("notes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var attachment handoff.ArtifactReference
	if err := json.Unmarshal(run("env", "handoff", "attach", "--session", "handoff-test", "--file", attachmentSource, "-o", "json"), &attachment); err != nil {
		t.Fatal(err)
	}
	if attachment.Kind != "exchange" || attachment.Path == "" {
		t.Fatalf("attachment = %+v", attachment)
	}

	requestPath := filepath.Join(t.TempDir(), "request.json")
	request := handoff.Request{
		IntendedRole: "reviewer", Objective: "Review it", WorkCompleted: "Built it",
		WorkRemaining: "Review it", MessageForNextAgent: "Look for races", RecommendedNextAction: "Run tests",
	}
	requestJSON, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(requestPath, requestJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	var envelope handoff.Envelope
	if err := json.Unmarshal(run("env", "handoff", "create", "--session", "handoff-test", "--request-file", requestPath, "-o", "json"), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.ID == "" || envelope.Sender != "claude-reviewer" {
		t.Fatalf("envelope = %+v", envelope)
	}
	if len(envelope.VerificationReferences) != 1 || envelope.VerificationReferences[0].System != "sparkwing" || envelope.VerificationReferences[0].Reference != "run-live/gate" {
		t.Fatalf("live verification = %+v", envelope.VerificationReferences)
	}

	listed := decodeNDJSON[handoff.Summary](t, run("env", "handoff", "list", "--session", "handoff-test", "-o", "json"))
	if len(listed) != 1 || listed[0].Envelope.ID != envelope.ID || listed[0].Receipt != nil {
		t.Fatalf("list = %+v", listed)
	}
	if got := bytes.TrimSpace(run("env", "handoff", "list", "--session", "handoff-test", "-o", "plain")); string(got) != envelope.ID {
		t.Fatalf("plain list = %q, want %q", got, envelope.ID)
	}
	var receipt handoff.Receipt
	if err := json.Unmarshal(run("env", "handoff", "accept", "--session", "handoff-test", "--id", envelope.ID, "-o", "json"), &receipt); err != nil {
		t.Fatal(err)
	}
	if receipt.EnvelopeID != envelope.ID || receipt.Disposition != "accepted" {
		t.Fatalf("receipt = %+v", receipt)
	}
	var shown handoff.Summary
	if err := json.Unmarshal(run("env", "handoff", "show", "--session", "handoff-test", "--id", envelope.ID, "-o", "json"), &shown); err != nil {
		t.Fatal(err)
	}
	if shown.Receipt == nil || shown.Receipt.ID != receipt.ID {
		t.Fatalf("show = %+v", shown)
	}
}
