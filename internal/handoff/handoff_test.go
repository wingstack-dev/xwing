package handoff

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/wingstack-dev/xwing/internal/env"
)

func TestEnvelopeDerivesLiveFactsAndKeepsImmutableDisposition(t *testing.T) {
	home := filepath.Join(t.TempDir(), "xwing-home")
	t.Setenv("XWING_HOME", home)
	t.Setenv("BITWING_AGENT", "codex-lead")
	repoRoot := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repoRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoRoot, "result.txt"), []byte("ready\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	session := env.Session{
		ID: "session-1", Number: 7, Name: "shared", Ticket: "work-ref",
		Repositories: []env.RepositoryState{{Name: "xwing", Path: repoRoot, Branch: "feature", HeadRevision: "abc123", BaseRevision: "def456", Dirty: true}},
	}

	attachmentSource := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(attachmentSource, []byte("private notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	attachment, err := AddArtifact(session.ID, attachmentSource, "notes.txt")
	if err != nil {
		t.Fatal(err)
	}
	request := validRequest()
	request.VerificationReferences = []VerificationReference{{System: "pipeline", Reference: "run-123/unit"}}
	request.ArtifactReferences = []ArtifactReference{
		attachment,
		{Kind: "repository", Repository: "xwing", Path: "result.txt"},
	}
	envelope, err := Create(session, request)
	if err != nil {
		t.Fatal(err)
	}
	if envelope.Sender != "codex-lead" || envelope.Session.ID != session.ID || envelope.Ticket != "work-ref" {
		t.Fatalf("derived facts = %+v", envelope)
	}
	if len(envelope.Repositories) != 1 || envelope.Repositories[0].Revision != "abc123" || !envelope.Repositories[0].Dirty {
		t.Fatalf("repository snapshot = %+v", envelope.Repositories)
	}
	if len(envelope.VerificationReferences) != 1 || envelope.VerificationReferences[0].Reference != "run-123/unit" {
		t.Fatalf("verification = %+v", envelope.VerificationReferences)
	}
	if info, err := os.Stat(ExchangePath(session.ID)); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("exchange permissions = %v, %v", info, err)
	}
	if info, err := os.Stat(filepath.Join(ExchangePath(session.ID), "envelopes", envelope.ID+".json")); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("envelope permissions = %v, %v", info, err)
	}

	receipt, err := Dispose(session.ID, envelope.ID, "accepted", "")
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Disposition != "accepted" || receipt.Actor != "codex-lead" {
		t.Fatalf("receipt = %+v", receipt)
	}
	if _, err := Dispose(session.ID, envelope.ID, "rejected", "changed my mind"); !errors.Is(err, ErrAlreadyDisposed) {
		t.Fatalf("second disposition error = %v", err)
	}
	summary, err := Show(session.ID, envelope.ID)
	if err != nil || summary.Receipt == nil || summary.Receipt.ID != receipt.ID {
		t.Fatalf("summary = %+v, %v", summary, err)
	}
	listed, err := List(session.ID)
	if err != nil || len(listed) != 1 || listed[0].Envelope.ID != envelope.ID {
		t.Fatalf("list = %+v, %v", listed, err)
	}
}

func TestSupersedeCreatesLinkedEnvelopeAndReceipt(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	session := env.Session{ID: "session-2", Number: 8, Name: "ticketless"}
	original, err := Create(session, validRequest())
	if err != nil {
		t.Fatal(err)
	}
	replacementRequest := validRequest()
	replacementRequest.MessageForNextAgent = "Use the corrected scope."
	replacement, receipt, err := Supersede(session, original.ID, replacementRequest, "scope changed")
	if err != nil {
		t.Fatal(err)
	}
	if replacement.Supersedes != original.ID || receipt.ReplacementID != replacement.ID || receipt.Disposition != "superseded" {
		t.Fatalf("replacement = %+v receipt = %+v", replacement, receipt)
	}
	if replacement.Ticket != "" {
		t.Fatalf("ticketless replacement gained ticket %q", replacement.Ticket)
	}
	if _, _, err := Supersede(session, original.ID, validRequest(), "again"); !errors.Is(err, ErrAlreadyDisposed) {
		t.Fatalf("second supersede error = %v", err)
	}
}

func TestConcurrentDispositionProducesOneReceipt(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	session := env.Session{ID: "session-concurrent"}
	envelope, err := Create(session, validRequest())
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(ExchangePath(session.ID), "envelopes", envelope.ID+".json"))
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, disposition := range []string{"accepted", "rejected"} {
		wg.Add(1)
		go func(disposition string) {
			defer wg.Done()
			reason := ""
			if disposition == "rejected" {
				reason = "not ready"
			}
			_, disposeErr := Dispose(session.ID, envelope.ID, disposition, reason)
			errs <- disposeErr
		}(disposition)
	}
	wg.Wait()
	close(errs)
	succeeded, alreadyDisposed := 0, 0
	for disposeErr := range errs {
		switch {
		case disposeErr == nil:
			succeeded++
		case errors.Is(disposeErr, ErrAlreadyDisposed):
			alreadyDisposed++
		default:
			t.Fatalf("unexpected disposition error: %v", disposeErr)
		}
	}
	if succeeded != 1 || alreadyDisposed != 1 {
		t.Fatalf("succeeded=%d already-disposed=%d", succeeded, alreadyDisposed)
	}
	after, err := os.ReadFile(filepath.Join(ExchangePath(session.ID), "envelopes", envelope.ID+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatal("disposition mutated the envelope")
	}
}

func TestValidationRefusesMissingJudgmentAndEscapingArtifacts(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	repoRoot := t.TempDir()
	session := env.Session{ID: "session-3", Repositories: []env.RepositoryState{{Name: "repo", Path: repoRoot}}}

	for field, mutate := range map[string]func(*Request){
		"message_for_next_agent":  func(r *Request) { r.MessageForNextAgent = "" },
		"recommended_next_action": func(r *Request) { r.RecommendedNextAction = "" },
		"work_completed":          func(r *Request) { r.WorkCompleted = "" },
	} {
		t.Run(field, func(t *testing.T) {
			request := validRequest()
			mutate(&request)
			if _, err := Create(session, request); err == nil || !strings.Contains(err.Error(), field) {
				t.Fatalf("error = %v", err)
			}
		})
	}
	for _, ref := range []ArtifactReference{
		{Kind: "exchange", Path: "../secret"},
		{Kind: "repository", Repository: "repo", Path: "/etc/passwd"},
		{Kind: "repository", Repository: "repo", Path: "missing"},
	} {
		request := validRequest()
		request.ArtifactReferences = []ArtifactReference{ref}
		if _, err := Create(session, request); err == nil {
			t.Fatalf("artifact %+v was accepted", ref)
		}
	}
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("private\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(repoRoot, "escape-link")); err != nil {
		t.Fatal(err)
	}
	request := validRequest()
	request.ArtifactReferences = []ArtifactReference{{Kind: "repository", Repository: "repo", Path: "escape-link"}}
	if _, err := Create(session, request); err == nil {
		t.Fatal("symlink escaping the repository root was accepted")
	}
	if _, err := Dispose(session.ID, "../escape", "accepted", ""); err == nil {
		t.Fatal("escaping handoff ID was accepted")
	}
	if _, err := Dispose(session.ID, "missing", "rejected", ""); err == nil || !strings.Contains(err.Error(), "reason") {
		t.Fatalf("reject without reason = %v", err)
	}
}

func TestExchangeRefusesSymlinkedStorageDirectories(t *testing.T) {
	for _, child := range []string{"", "envelopes", "receipts", "artifacts"} {
		t.Run(child, func(t *testing.T) {
			t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
			session := env.Session{ID: "session-symlink"}
			root, err := Ensure(session.ID)
			if err != nil {
				t.Fatal(err)
			}
			target := root
			if child != "" {
				target = filepath.Join(root, child)
			}
			if err := os.RemoveAll(target); err != nil {
				t.Fatal(err)
			}
			outside := t.TempDir()
			if err := os.Symlink(outside, target); err != nil {
				t.Fatal(err)
			}
			if _, err := Create(session, validRequest()); err == nil || !strings.Contains(err.Error(), "real directory") {
				t.Fatalf("Create with symlinked %q = %v", child, err)
			}
			entries, err := os.ReadDir(outside)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatalf("symlink target received files: %+v", entries)
			}
		})
	}
}

func validRequest() Request {
	return Request{
		IntendedRole: "reviewer", Objective: "Review the implementation",
		WorkCompleted: "Built and tested", WorkRemaining: "Independent review",
		MessageForNextAgent: "Check concurrency closely.", RecommendedNextAction: "Run focused tests.",
	}
}
