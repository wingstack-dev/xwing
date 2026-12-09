// Package handoff owns the provider-neutral exchange records attached to an Xwing
// session. The files are plain JSON so another agent or executor can resume work
// without the process that created them.
package handoff

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/wingstack-dev/xwing/internal/env"
)

const (
	EnvelopeVersion = "xwing.handoff/v1"
	ReceiptVersion  = "xwing.handoff-receipt/v1"
)

var ErrAlreadyDisposed = errors.New("handoff already has a disposition receipt")

// Request contains only sender judgment. Create derives identity, repository,
// revision, actor, and time facts from the live session and process.
type Request struct {
	IntendedRole           string                  `json:"intended_role"`
	Objective              string                  `json:"objective"`
	WorkCompleted          string                  `json:"work_completed"`
	WorkRemaining          string                  `json:"work_remaining"`
	MessageForNextAgent    string                  `json:"message_for_next_agent"`
	RecommendedNextAction  string                  `json:"recommended_next_action"`
	OpenRisks              []string                `json:"open_risks,omitempty"`
	OpenDecisions          []string                `json:"open_decisions,omitempty"`
	ArtifactReferences     []ArtifactReference     `json:"artifact_references,omitempty"`
	VerificationReferences []VerificationReference `json:"verification_references,omitempty"`
	Ticket                 string                  `json:"ticket,omitempty"`
	Stage                  string                  `json:"stage,omitempty"`
}

// ArtifactReference points to an existing file without embedding its content.
type ArtifactReference struct {
	Kind        string `json:"kind"`
	Repository  string `json:"repository,omitempty"`
	Path        string `json:"path"`
	Description string `json:"description,omitempty"`
}

type VerificationReference struct {
	System     string `json:"system"`
	Reference  string `json:"reference"`
	Repository string `json:"repository,omitempty"`
}

// RepositorySnapshot records revision facts at envelope creation time.
type RepositorySnapshot struct {
	Name         string `json:"name"`
	Branch       string `json:"branch"`
	Revision     string `json:"revision,omitempty"`
	BaseRevision string `json:"base_revision,omitempty"`
	Dirty        bool   `json:"dirty"`
}

type SessionSnapshot struct {
	ID     string `json:"id"`
	Number int    `json:"number,omitempty"`
	Name   string `json:"name,omitempty"`
}

// Envelope is an immutable handoff record derived from one live session.
type Envelope struct {
	Version                string                  `json:"version"`
	ID                     string                  `json:"id"`
	CreatedAt              string                  `json:"created_at"`
	Sender                 string                  `json:"sender"`
	Session                SessionSnapshot         `json:"session"`
	Repositories           []RepositorySnapshot    `json:"repositories"`
	IntendedRole           string                  `json:"intended_role"`
	Objective              string                  `json:"objective"`
	WorkCompleted          string                  `json:"work_completed"`
	WorkRemaining          string                  `json:"work_remaining"`
	MessageForNextAgent    string                  `json:"message_for_next_agent"`
	RecommendedNextAction  string                  `json:"recommended_next_action"`
	OpenRisks              []string                `json:"open_risks,omitempty"`
	OpenDecisions          []string                `json:"open_decisions,omitempty"`
	ArtifactReferences     []ArtifactReference     `json:"artifact_references,omitempty"`
	VerificationReferences []VerificationReference `json:"verification_references,omitempty"`
	Ticket                 string                  `json:"ticket,omitempty"`
	Stage                  string                  `json:"stage,omitempty"`
	Supersedes             string                  `json:"supersedes,omitempty"`
}

// Receipt is the immutable final disposition of an envelope.
type Receipt struct {
	Version       string `json:"version"`
	ID            string `json:"id"`
	EnvelopeID    string `json:"envelope_id"`
	Disposition   string `json:"disposition"`
	Reason        string `json:"reason,omitempty"`
	ReplacementID string `json:"replacement_id,omitempty"`
	Actor         string `json:"actor"`
	CreatedAt     string `json:"created_at"`
}

type Summary struct {
	Envelope Envelope `json:"envelope"`
	Receipt  *Receipt `json:"receipt,omitempty"`
}

func ExchangePath(sessionID string) string {
	return env.SessionExchangePath(sessionID)
}

func Ensure(sessionID string) (string, error) {
	root := ExchangePath(sessionID)
	if err := os.MkdirAll(filepath.Dir(root), 0o755); err != nil {
		return "", fmt.Errorf("create session directory: %w", err)
	}
	dirs := []string{root}
	for _, name := range env.SessionExchangeDirectories() {
		dirs = append(dirs, filepath.Join(root, name))
	}
	for _, dir := range dirs {
		if err := ensurePrivateDirectory(dir); err != nil {
			return "", fmt.Errorf("create exchange directory: %w", err)
		}
	}
	return root, nil
}

func ensurePrivateDirectory(path string) error {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		if err := os.Mkdir(path, 0o700); err != nil && !os.IsExist(err) {
			return err
		}
		info, err = os.Lstat(path)
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("%s must be a real directory, not a symlink or file", path)
	}
	return os.Chmod(path, 0o700)
}

func Create(session env.Session, request Request) (Envelope, error) {
	return create(session, request, "")
}

func create(session env.Session, request Request, supersedes string) (Envelope, error) {
	request = normalizeRequest(request)
	if err := validateRequest(session, request); err != nil {
		return Envelope{}, err
	}
	root, err := Ensure(session.ID)
	if err != nil {
		return Envelope{}, err
	}
	now := time.Now().UTC()
	id, err := newID("handoff", now)
	if err != nil {
		return Envelope{}, err
	}
	ticket := request.Ticket
	if ticket == "" {
		ticket = strings.TrimSpace(session.Ticket)
	}
	envelope := Envelope{
		Version: EnvelopeVersion, ID: id, CreatedAt: now.Format(time.RFC3339Nano), Sender: actor(),
		Session:      SessionSnapshot{ID: session.ID, Number: session.Number, Name: session.Name},
		Repositories: snapshotRepositories(session.Repositories), IntendedRole: request.IntendedRole,
		Objective: request.Objective, WorkCompleted: request.WorkCompleted,
		WorkRemaining: request.WorkRemaining, MessageForNextAgent: request.MessageForNextAgent,
		RecommendedNextAction: request.RecommendedNextAction, OpenRisks: request.OpenRisks,
		OpenDecisions: request.OpenDecisions, ArtifactReferences: request.ArtifactReferences,
		VerificationReferences: request.VerificationReferences,
		Ticket:                 ticket, Stage: request.Stage, Supersedes: supersedes,
	}
	if err := writeExclusiveJSON(filepath.Join(root, env.ExchangeEnvelopes, id+".json"), envelope); err != nil {
		return Envelope{}, err
	}
	return envelope, nil
}

func Show(sessionID, id string) (Summary, error) {
	id, err := normalizedID(id)
	if err != nil {
		return Summary{}, err
	}
	root, err := Ensure(sessionID)
	if err != nil {
		return Summary{}, err
	}
	envelope, err := readEnvelope(filepath.Join(root, env.ExchangeEnvelopes, id+".json"))
	if err != nil {
		return Summary{}, err
	}
	receipt, err := readReceipt(filepath.Join(root, env.ExchangeReceipts, envelope.ID+".json"))
	if err != nil && !os.IsNotExist(err) {
		return Summary{}, err
	}
	if os.IsNotExist(err) {
		receipt = nil
	}
	return Summary{Envelope: envelope, Receipt: receipt}, nil
}

// List returns every session envelope in newest-first order.
func List(sessionID string) ([]Summary, error) {
	root, err := Ensure(sessionID)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(filepath.Join(root, env.ExchangeEnvelopes))
	if err != nil {
		return nil, err
	}
	result := make([]Summary, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		summary, readErr := Show(sessionID, strings.TrimSuffix(entry.Name(), ".json"))
		if readErr != nil {
			return nil, readErr
		}
		result = append(result, summary)
	}
	sort.Slice(result, func(i, j int) bool {
		left, right := envelopeInstant(result[i].Envelope.CreatedAt), envelopeInstant(result[j].Envelope.CreatedAt)
		if left.Equal(right) {
			return result[i].Envelope.ID > result[j].Envelope.ID
		}
		return left.After(right)
	})
	return result, nil
}

// bug: RFC3339Nano trims trailing zeros, so string order puts .6Z after .677178Z.
func envelopeInstant(value string) time.Time {
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}
	}
	return parsed
}

// Dispose accepts or rejects an open envelope exactly once.
func Dispose(sessionID, id, disposition, reason string) (Receipt, error) {
	disposition = strings.ToLower(strings.TrimSpace(disposition))
	if disposition != "accepted" && disposition != "rejected" {
		return Receipt{}, fmt.Errorf("invalid disposition %q; valid values: accepted, rejected", disposition)
	}
	if disposition == "rejected" && strings.TrimSpace(reason) == "" {
		return Receipt{}, fmt.Errorf("reject needs a reason")
	}
	if len(reason) > 8<<10 {
		return Receipt{}, fmt.Errorf("reason exceeds 8 KiB")
	}
	id, err := normalizedID(id)
	if err != nil {
		return Receipt{}, err
	}
	if _, err := Show(sessionID, id); err != nil {
		return Receipt{}, err
	}
	return writeReceipt(sessionID, id, disposition, reason, "")
}

// Supersede creates a linked replacement and closes the original envelope.
func Supersede(session env.Session, id string, request Request, reason string) (Envelope, Receipt, error) {
	var err error
	id, err = normalizedID(id)
	if err != nil {
		return Envelope{}, Receipt{}, err
	}
	if strings.TrimSpace(reason) == "" {
		return Envelope{}, Receipt{}, fmt.Errorf("supersede needs a reason")
	}
	if len(reason) > 8<<10 {
		return Envelope{}, Receipt{}, fmt.Errorf("reason exceeds 8 KiB")
	}
	if _, err := Show(session.ID, id); err != nil {
		return Envelope{}, Receipt{}, err
	}
	root, err := Ensure(session.ID)
	if err != nil {
		return Envelope{}, Receipt{}, err
	}
	if _, err := os.Stat(filepath.Join(root, env.ExchangeReceipts, id+".json")); err == nil {
		return Envelope{}, Receipt{}, ErrAlreadyDisposed
	} else if !os.IsNotExist(err) {
		return Envelope{}, Receipt{}, err
	}
	replacement, err := create(session, request, id)
	if err != nil {
		return Envelope{}, Receipt{}, err
	}
	receipt, err := writeReceiptUnlocked(session.ID, id, "superseded", reason, replacement.ID)
	if err != nil {
		_ = os.Remove(filepath.Join(root, env.ExchangeEnvelopes, replacement.ID+".json"))
	}
	return replacement, receipt, err
}

// AddArtifact copies one regular file into the session exchange.
func AddArtifact(sessionID, source, name string) (ArtifactReference, error) {
	root, err := Ensure(sessionID)
	if err != nil {
		return ArtifactReference{}, err
	}
	source = filepath.Clean(source)
	info, err := os.Stat(source)
	if err != nil {
		return ArtifactReference{}, fmt.Errorf("read artifact: %w", err)
	}
	if !info.Mode().IsRegular() {
		return ArtifactReference{}, fmt.Errorf("artifact must be a regular file")
	}
	if strings.TrimSpace(name) == "" {
		name = filepath.Base(source)
	}
	name, err = safeRelative(name)
	if err != nil || strings.Contains(name, string(filepath.Separator)) {
		return ArtifactReference{}, fmt.Errorf("artifact name must be one safe file name")
	}
	id, err := newID("artifact", time.Now().UTC())
	if err != nil {
		return ArtifactReference{}, err
	}
	rel := filepath.ToSlash(filepath.Join(env.ExchangeArtifacts, id+"-"+name))
	destination := filepath.Join(root, filepath.FromSlash(rel))
	in, err := os.Open(source)
	if err != nil {
		return ArtifactReference{}, err
	}
	defer in.Close()
	out, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return ArtifactReference{}, err
	}
	_, copyErr := io.Copy(out, in)
	if copyErr != nil {
		_ = out.Close()
		_ = os.Remove(destination)
		return ArtifactReference{}, copyErr
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(destination)
		return ArtifactReference{}, err
	}
	closeErr := out.Close()
	if closeErr != nil {
		_ = os.Remove(destination)
		return ArtifactReference{}, closeErr
	}
	return ArtifactReference{Kind: "exchange", Path: rel}, nil
}

func writeReceipt(sessionID, id, disposition, reason, replacement string) (Receipt, error) {
	if _, err := Ensure(sessionID); err != nil {
		return Receipt{}, err
	}
	return writeReceiptUnlocked(sessionID, id, disposition, reason, replacement)
}

func writeReceiptUnlocked(sessionID, id, disposition, reason, replacement string) (Receipt, error) {
	root := ExchangePath(sessionID)
	now := time.Now().UTC()
	receiptID, err := newID("receipt", now)
	if err != nil {
		return Receipt{}, err
	}
	receipt := Receipt{
		Version: ReceiptVersion, ID: receiptID, EnvelopeID: id, Disposition: disposition,
		Reason: strings.TrimSpace(reason), ReplacementID: replacement, Actor: actor(), CreatedAt: now.Format(time.RFC3339Nano),
	}
	if err := writeExclusiveJSON(filepath.Join(root, env.ExchangeReceipts, id+".json"), receipt); err != nil {
		if os.IsExist(err) {
			return Receipt{}, ErrAlreadyDisposed
		}
		return Receipt{}, err
	}
	return receipt, nil
}

func validateRequest(session env.Session, request Request) error {
	required := []struct {
		name, value string
	}{
		{"intended_role", request.IntendedRole},
		{"objective", request.Objective},
		{"work_completed", request.WorkCompleted},
		{"work_remaining", request.WorkRemaining},
		{"message_for_next_agent", request.MessageForNextAgent},
		{"recommended_next_action", request.RecommendedNextAction},
	}
	for _, field := range required {
		if strings.TrimSpace(field.value) == "" {
			return fmt.Errorf("%s is required", field.name)
		}
		if len(field.value) > 8<<10 {
			return fmt.Errorf("%s exceeds 8 KiB", field.name)
		}
	}
	for name, values := range map[string][]string{"open_risks": request.OpenRisks, "open_decisions": request.OpenDecisions} {
		for i, value := range values {
			if len(value) > 8<<10 {
				return fmt.Errorf("%s[%d] exceeds 8 KiB", name, i)
			}
		}
	}
	if len(request.Ticket) > 256 || len(request.Stage) > 256 {
		return fmt.Errorf("ticket and stage must not exceed 256 bytes")
	}
	if len(request.ArtifactReferences) > 256 || len(request.VerificationReferences) > 256 {
		return fmt.Errorf("artifact and verification references must not exceed 256 entries")
	}
	for i := range request.ArtifactReferences {
		if len(request.ArtifactReferences[i].Description) > 8<<10 {
			return fmt.Errorf("artifact_references[%d].description exceeds 8 KiB", i)
		}
		if err := validateArtifact(session, request.ArtifactReferences[i]); err != nil {
			return fmt.Errorf("artifact_references[%d]: %w", i, err)
		}
	}
	for i, ref := range request.VerificationReferences {
		if strings.TrimSpace(ref.System) == "" || strings.TrimSpace(ref.Reference) == "" {
			return fmt.Errorf("verification_references[%d] needs system and reference", i)
		}
		if len(ref.System) > 256 || len(ref.Repository) > 256 || len(ref.Reference) > 8<<10 || strings.ContainsAny(ref.Reference, "\r\n") {
			return fmt.Errorf("verification_references[%d] must be one logical reference", i)
		}
	}
	return nil
}

func normalizeRequest(request Request) Request {
	request.IntendedRole = strings.TrimSpace(request.IntendedRole)
	request.Objective = strings.TrimSpace(request.Objective)
	request.WorkCompleted = strings.TrimSpace(request.WorkCompleted)
	request.WorkRemaining = strings.TrimSpace(request.WorkRemaining)
	request.MessageForNextAgent = strings.TrimSpace(request.MessageForNextAgent)
	request.RecommendedNextAction = strings.TrimSpace(request.RecommendedNextAction)
	request.OpenRisks = cleanStrings(request.OpenRisks)
	request.OpenDecisions = cleanStrings(request.OpenDecisions)
	request.Ticket = strings.TrimSpace(request.Ticket)
	request.Stage = strings.TrimSpace(request.Stage)
	for i := range request.ArtifactReferences {
		ref := &request.ArtifactReferences[i]
		ref.Kind = strings.ToLower(strings.TrimSpace(ref.Kind))
		ref.Repository = strings.TrimSpace(ref.Repository)
		ref.Path = filepath.ToSlash(filepath.Clean(filepath.FromSlash(strings.TrimSpace(ref.Path))))
		ref.Description = strings.TrimSpace(ref.Description)
	}
	for i := range request.VerificationReferences {
		ref := &request.VerificationReferences[i]
		ref.System = strings.TrimSpace(ref.System)
		ref.Reference = strings.TrimSpace(ref.Reference)
		ref.Repository = strings.TrimSpace(ref.Repository)
	}
	return request
}

func validateArtifact(session env.Session, ref ArtifactReference) error {
	rel, err := safeRelative(ref.Path)
	if err != nil {
		return err
	}
	switch ref.Kind {
	case "exchange":
		if rel == env.ExchangeArtifacts || !strings.HasPrefix(filepath.ToSlash(rel), env.ExchangeArtifacts+"/") {
			return fmt.Errorf("exchange artifact path must be under artifacts/")
		}
		if !regularWithin(ExchangePath(session.ID), rel) {
			return fmt.Errorf("exchange artifact %q does not exist as a regular file", ref.Path)
		}
	case "repository":
		var matches []env.RepositoryState
		for _, repo := range session.Repositories {
			if repo.Name == strings.TrimSpace(ref.Repository) {
				matches = append(matches, repo)
			}
		}
		if len(matches) != 1 {
			return fmt.Errorf("repository %q does not uniquely identify a session member", ref.Repository)
		}
		if !regularWithin(matches[0].Path, rel) {
			return fmt.Errorf("repository artifact %q does not exist as a regular file", ref.Path)
		}
	default:
		return fmt.Errorf("kind must be exchange or repository")
	}
	return nil
}

func safeRelative(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" || filepath.IsAbs(value) {
		return "", fmt.Errorf("path must be relative")
	}
	clean := filepath.Clean(filepath.FromSlash(value))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes the exchange or repository root")
	}
	return clean, nil
}

func normalizedID(id string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" || filepath.Base(id) != id || strings.ContainsAny(id, `/\\`) {
		return "", fmt.Errorf("invalid handoff id %q", id)
	}
	return id, nil
}

func regularWithin(root, relative string) bool {
	root, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	target, err := filepath.EvalSymlinks(filepath.Join(root, relative))
	if err != nil {
		return false
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(resolvedRoot, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	info, err := os.Stat(target)
	return err == nil && info.Mode().IsRegular()
}

func snapshotRepositories(repositories []env.RepositoryState) []RepositorySnapshot {
	result := make([]RepositorySnapshot, 0, len(repositories))
	for _, repo := range repositories {
		result = append(result, RepositorySnapshot{Name: repo.Name, Branch: repo.Branch, Revision: repo.HeadRevision, BaseRevision: repo.BaseRevision, Dirty: repo.Dirty})
	}
	return result
}

func actor() string {
	for _, key := range []string{"BITWING_AGENT", "USER"} {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" {
			return value
		}
	}
	return "unknown"
}

func cleanStrings(values []string) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			result = append(result, value)
		}
	}
	return result
}

func newID(prefix string, now time.Time) (string, error) {
	var random [6]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s-%s-%s", prefix, now.Format("20060102T150405Z"), hex.EncodeToString(random[:])), nil
}

func writeExclusiveJSON(path string, value any) error {
	dir := filepath.Dir(path)
	file, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-")
	if err != nil {
		return err
	}
	temporary := file.Name()
	defer func() { _ = os.Remove(temporary) }()
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return err
	}
	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	encodeErr := encoder.Encode(value)
	if encodeErr != nil {
		_ = file.Close()
		return encodeErr
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	// safety: linking publishes fully-written bytes without replacing an immutable record
	// another writer may have won.
	return os.Link(temporary, path)
}

func readEnvelope(path string) (Envelope, error) {
	var envelope Envelope
	if err := readJSON(path, &envelope); err != nil {
		return Envelope{}, err
	}
	if envelope.Version != EnvelopeVersion || envelope.ID == "" {
		return Envelope{}, fmt.Errorf("invalid handoff envelope %s", path)
	}
	return envelope, nil
}

func readReceipt(path string) (*Receipt, error) {
	var receipt Receipt
	if err := readJSON(path, &receipt); err != nil {
		return nil, err
	}
	if receipt.Version != ReceiptVersion || receipt.ID == "" {
		return nil, fmt.Errorf("invalid handoff receipt %s", path)
	}
	return &receipt, nil
}

func readJSON(path string, target any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	return nil
}
