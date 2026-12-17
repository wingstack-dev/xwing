package env

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const sessionSchemaVersion = 2

type Annotation struct {
	Value     string `json:"value" yaml:"value"`
	Title     string `json:"title,omitempty" yaml:"title,omitempty"`
	CreatedAt string `json:"created_at" yaml:"created_at"`
}

type PendingRepository struct {
	Name            string `json:"name" yaml:"name"`
	Source          string `json:"source" yaml:"source"`
	Branch          string `json:"branch" yaml:"branch"`
	Base            string `json:"base,omitempty" yaml:"base,omitempty"`
	Error           string `json:"error" yaml:"error"`
	LastAttemptedAt string `json:"last_attempted_at" yaml:"last_attempted_at"`
}

// DependencyRefreshError reports best-effort dependency setup failures after
// the updated session has already been persisted.
type DependencyRefreshError struct {
	Failures []string
}

func (e *DependencyRefreshError) Error() string {
	return "refresh dependencies: " + strings.Join(e.Failures, "; ")
}

func IsDependencyRefreshError(err error) bool {
	var dependencyErr *DependencyRefreshError
	return errors.As(err, &dependencyErr)
}

type CopyPolicy struct {
	Include []string `json:"include,omitempty" yaml:"include,omitempty"`
	Exclude []string `json:"exclude,omitempty" yaml:"exclude,omitempty"`
}

// DependencySpec is the portable setup declaration copied from repository
// configuration. Paths are worktree-relative; Xwing never installs outside it.
type DependencySpec struct {
	Path     string `json:"path" yaml:"path"`
	Manager  string `json:"manager,omitempty" yaml:"manager,omitempty"`
	Lockfile string `json:"lockfile,omitempty" yaml:"lockfile,omitempty"`
	Runtime  string `json:"runtime,omitempty" yaml:"runtime,omitempty"`
}

// DependencyState records the declared package root and the identity of the
// install currently materialized there.
type DependencyState struct {
	DependencySpec `json:",inline" yaml:",inline"`
	Status         string `json:"status" yaml:"status"`
	Reason         string `json:"reason,omitempty" yaml:"reason,omitempty"`
	LockfileDigest string `json:"lockfile_digest,omitempty" yaml:"lockfile_digest,omitempty"`
	Identity       string `json:"identity,omitempty" yaml:"identity,omitempty"`
	InstallKey     string `json:"install_key,omitempty" yaml:"install_key,omitempty"`
	CachePath      string `json:"cache_path,omitempty" yaml:"cache_path,omitempty"`
	InstalledAt    string `json:"installed_at,omitempty" yaml:"installed_at,omitempty"`
}

type Hooks struct {
	Enter   []string `json:"enter,omitempty" yaml:"enter,omitempty"`
	Refresh []string `json:"refresh,omitempty" yaml:"refresh,omitempty"`
	Archive []string `json:"archive,omitempty" yaml:"archive,omitempty"`
}

// FreshnessPolicy controls how a repository is reconciled with its remote base.
type FreshnessPolicy string

const (
	FreshnessOff         FreshnessPolicy = "off"
	FreshnessFetch       FreshnessPolicy = "fetch"
	FreshnessRebase      FreshnessPolicy = "rebase"
	FreshnessStashRebase FreshnessPolicy = "stash-rebase"
)

// PublishedPolicy controls whether Xwing may rewrite a branch that exists on
// a remote.
type PublishedPolicy string

const (
	PublishedDeny  PublishedPolicy = "deny"
	PublishedAllow PublishedPolicy = "allow"
)

// Session is an immutable environment identity with mutable human metadata
// and zero or more repository memberships.
type Session struct {
	Version           int          `json:"version" yaml:"version"`
	ID                string       `json:"id" yaml:"id"`
	Number            int          `json:"number,omitempty" yaml:"number,omitempty"`
	Path              string       `json:"path" yaml:"-"`
	ExchangePath      string       `json:"exchange_path" yaml:"-"`
	EvidencePath      string       `json:"evidence_path" yaml:"-"`
	ScratchPath       string       `json:"scratch_path" yaml:"-"`
	Name              string       `json:"name,omitempty" yaml:"name,omitempty"`
	Ticket            string       `json:"ticket,omitempty" yaml:"ticket,omitempty"`
	Tickets           []Annotation `json:"tickets,omitempty" yaml:"tickets,omitempty"`
	PullRequests      []Annotation `json:"pull_requests,omitempty" yaml:"pull_requests,omitempty"`
	Notes             []Annotation `json:"notes,omitempty" yaml:"notes,omitempty"`
	Profile           string       `json:"profile,omitempty" yaml:"profile,omitempty"`
	Agent             bool         `json:"agent,omitempty" yaml:"agent,omitempty"`
	Hooks             Hooks        `json:"hooks,omitempty" yaml:"hooks,omitempty"`
	Copy              CopyPolicy   `json:"copy,omitempty" yaml:"copy,omitempty"`
	CopyManaged       bool         `json:"copy_managed,omitempty" yaml:"copy_managed,omitempty"`
	Command           string       `json:"command,omitempty" yaml:"command,omitempty"`
	Status            string       `json:"status,omitempty" yaml:"status,omitempty"`
	ArchivedAt        string       `json:"archived_at,omitempty" yaml:"archived_at,omitempty"`
	HasOwnedSnapshots bool         `json:"has_owned_snapshots,omitempty" yaml:"has_owned_snapshots,omitempty"`
	// Lifecycle is computed on request and never stored in the manifest.
	Lifecycle           *Lifecycle          `json:"lifecycle,omitempty" yaml:"-"`
	CreatedAt           string              `json:"created_at" yaml:"created_at"`
	UpdatedAt           string              `json:"updated_at" yaml:"updated_at"`
	LastEnteredAt       string              `json:"last_entered_at,omitempty" yaml:"last_entered_at,omitempty"`
	Freshness           FreshnessPolicy     `json:"freshness" yaml:"freshness"`
	Published           PublishedPolicy     `json:"published" yaml:"published"`
	References          []RepositoryState   `json:"references,omitempty" yaml:"references,omitempty"`
	Repositories        []RepositoryState   `json:"repositories" yaml:"repositories"`
	PendingRepositories []PendingRepository `json:"pending_repositories,omitempty" yaml:"pending_repositories,omitempty"`
	Bundle              *BundleState        `json:"bundle,omitempty" yaml:"bundle,omitempty"`
}

// MarshalJSON publishes the authoritative environment root so consumers never
// reconstruct it from XWING_HOME or Xwing's private layout.
func (s Session) MarshalJSON() ([]byte, error) {
	type sessionJSON Session
	s.Path = sessionStorageRoot(s)
	s.ExchangePath = filepath.Join(s.Path, ".exchange")
	s.EvidencePath = ResolveSessionEvidencePath(s.ID)
	s.ScratchPath = filepath.Join(s.Path, EnvScratchDirName)
	return json.Marshal(sessionJSON(s))
}

type RepositoryState struct {
	ReferenceRevision  string            `json:"reference_revision,omitempty" yaml:"reference_revision,omitempty"`
	Name               string            `json:"name" yaml:"name"`
	Source             string            `json:"source" yaml:"source"`
	Path               string            `json:"path" yaml:"path"`
	State              string            `json:"state" yaml:"state"`
	Branch             string            `json:"branch" yaml:"branch"`
	Base               string            `json:"base" yaml:"base"`
	RemoteBase         string            `json:"remote_base,omitempty" yaml:"remote_base,omitempty"`
	LastFetch          string            `json:"last_fetch,omitempty" yaml:"last_fetch,omitempty"`
	BaseRevision       string            `json:"base_revision,omitempty" yaml:"base_revision,omitempty"`
	HeadRevision       string            `json:"head_revision,omitempty" yaml:"head_revision,omitempty"`
	Ahead              int               `json:"ahead" yaml:"ahead"`
	Behind             int               `json:"behind" yaml:"behind"`
	Dirty              bool              `json:"dirty" yaml:"dirty"`
	Published          bool              `json:"published" yaml:"published"`
	Stale              bool              `json:"stale" yaml:"stale"`
	RefreshResult      string            `json:"refresh_result,omitempty" yaml:"refresh_result,omitempty"`
	RefreshReason      string            `json:"refresh_reason,omitempty" yaml:"refresh_reason,omitempty"`
	Legacy             bool              `json:"legacy,omitempty" yaml:"legacy,omitempty"`
	Copy               CopyPolicy        `json:"copy,omitempty" yaml:"copy,omitempty"`
	Dependencies       []DependencyState `json:"dependencies,omitempty" yaml:"dependencies,omitempty"`
	ArchiveSnapshot    bool              `json:"archive_snapshot,omitempty" yaml:"archive_snapshot,omitempty"`
	ArchiveRef         string            `json:"archive_ref,omitempty" yaml:"archive_ref,omitempty"`
	ArchiveDirty       bool              `json:"archive_dirty,omitempty" yaml:"archive_dirty,omitempty"`
	ArchiveSnapshotDir string            `json:"archive_snapshot_dir,omitempty" yaml:"archive_snapshot_dir,omitempty"`
}

func SessionsRoot() string { return filepath.Join(Home(), "envs") }

func sessionIDsRoot() string { return filepath.Join(Home(), "by-id") }

func SessionPath(id string) string {
	if target, err := os.Readlink(filepath.Join(sessionIDsRoot(), id)); err == nil {
		if !filepath.IsAbs(target) {
			target = filepath.Join(sessionIDsRoot(), target)
		}
		return filepath.Clean(target)
	}
	modern := filepath.Join(SessionsRoot(), id)
	if _, err := os.Stat(modern); err == nil {
		return modern
	}
	legacy := filepath.Join(Home(), "sessions", id)
	if _, err := os.Stat(legacy); err == nil {
		return legacy
	}
	return modern
}

// SessionExchangePath is the authoritative private exchange root for durable
// handoffs and their artifacts. Entries outside envelopes, receipts and artifacts
// are scratch that reclaim and maintain may remove.
func SessionExchangePath(id string) string {
	return filepath.Join(SessionPath(id), ".exchange")
}

const (
	// ExchangeEnvelopes names the directory for immutable handoff envelopes.
	ExchangeEnvelopes = "envelopes"
	// ExchangeReceipts names the directory for immutable disposition receipts.
	ExchangeReceipts = "receipts"
	// ExchangeArtifacts names the directory for durable handoff attachments.
	ExchangeArtifacts = "artifacts"
)

// SessionExchangeDirectories lists the handoff-owned directories that reclaim preserves.
func SessionExchangeDirectories() []string {
	return []string{ExchangeEnvelopes, ExchangeReceipts, ExchangeArtifacts}
}

func ensureSessionRoot(s Session) (string, error) {
	root, err := ensureSessionStorageRoot(s)
	if err != nil {
		return root, err
	}
	if err := ensureExchangeRoot(root); err != nil {
		return root, err
	}
	if err := ensureScratchRoot(root); err != nil {
		return root, err
	}
	if _, err := EnsureSessionEvidenceLink(root, s.ID); err != nil {
		return root, err
	}
	return root, nil
}

// ensureSessionStorageRoot omits the exchange directory so RestoreSession can
// move the archived one back as the single authoritative copy.
func ensureSessionStorageRoot(s Session) (string, error) {
	if root := SessionPath(s.ID); root != filepath.Join(SessionsRoot(), s.ID) {
		if err := os.MkdirAll(root, 0o755); err != nil {
			return root, err
		}
		return root, nil
	}
	// safety: existing opaque directories stay valid; new environments use their short
	// monotonic number as the visible path and keep the ID in the manifest.
	legacyRoot := filepath.Join(SessionsRoot(), s.ID)
	if _, err := os.Stat(legacyRoot); err == nil {
		if err := ensureSessionIDLink(s.ID, legacyRoot); err != nil {
			return legacyRoot, err
		}
		return legacyRoot, nil
	}
	if s.Number <= 0 {
		if err := os.MkdirAll(legacyRoot, 0o755); err != nil {
			return legacyRoot, err
		}
		return legacyRoot, nil
	}
	root := filepath.Join(SessionsRoot(), strconv.Itoa(s.Number))
	if _, statErr := os.Lstat(root); statErr == nil {
		if existing, loadErr := loadSessionAt(root); loadErr != nil || existing.ID != s.ID {
			return "", fmt.Errorf("environment directory %s is already occupied", root)
		}
	} else if !os.IsNotExist(statErr) {
		return "", statErr
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", err
	}
	if err := ensureSessionIDLink(s.ID, root); err != nil {
		return "", err
	}
	return root, nil
}

func ensureExchangeRoot(root string) error {
	exchange := filepath.Join(root, ".exchange")
	info, err := os.Lstat(exchange)
	if os.IsNotExist(err) {
		if err := os.Mkdir(exchange, 0o700); err != nil && !os.IsExist(err) {
			return err
		}
		info, err = os.Lstat(exchange)
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("session exchange path %s must be a real directory", exchange)
	}
	return os.Chmod(exchange, 0o700)
}

func ensureSessionIDLink(id, root string) error {
	if err := os.MkdirAll(sessionIDsRoot(), 0o755); err != nil {
		return err
	}
	link := filepath.Join(sessionIDsRoot(), id)
	if _, err := os.Lstat(link); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	rel, err := filepath.Rel(sessionIDsRoot(), root)
	if err != nil {
		return err
	}
	return os.Symlink(rel, link)
}

func manifestPath(id string) string {
	modern := filepath.Join(SessionPath(id), ".xwing")
	if _, err := os.Stat(modern); err == nil {
		return modern
	}
	legacy := filepath.Join(SessionPath(id), "environment.json")
	if _, err := os.Stat(legacy); err == nil {
		return legacy
	}
	return modern
}

// CreateSession creates an empty named session. Ticket is optional metadata and
// never participates in identity or filesystem path.
func CreateSession(name, ticket string, freshness FreshnessPolicy, published PublishedPolicy) (Session, bool, error) {
	return createSession(name, ticket, freshness, published, false)
}

// createExclusiveSession allocates a brand-new named session under the index
// lock and refuses any existing same-name session without modifying it.
func createExclusiveSession(name string, freshness FreshnessPolicy, published PublishedPolicy) (Session, error) {
	s, _, err := createSession(name, "", freshness, published, true)
	return s, err
}

func createSession(name, ticket string, freshness FreshnessPolicy, published PublishedPolicy, exclusive bool) (Session, bool, error) {
	release, err := acquireLock("sessions.index")
	if err != nil {
		return Session{}, false, err
	}
	defer release()
	name = strings.TrimSpace(name)
	if name == "" {
		return Session{}, false, fmt.Errorf("session name is required")
	}
	ticket = strings.TrimSpace(ticket)
	sessions, err := loadSessions()
	if err != nil {
		return Session{}, false, err
	}
	var named []Session
	for _, snapshot := range sessions {
		if snapshot.Name == name {
			named = append(named, snapshot)
		}
	}
	if len(named) > 1 {
		return Session{}, false, fmt.Errorf("session name %q is ambiguous", name)
	}
	if len(named) == 1 {
		if exclusive {
			return Session{}, false, fmt.Errorf("environment %q already exists (#%03d); choose a new bundle name", name, named[0].Number)
		}
		snapshot := named[0]
		if owner, kind := referenceOwner(sessions, name, snapshot.ID); owner != nil {
			return Session{}, false, fmt.Errorf("session name %q already identifies %s %q", name, kind, owner.Name)
		}
		if ticket != "" {
			if owner, kind := referenceOwner(sessions, ticket, snapshot.ID); owner != nil {
				return Session{}, false, fmt.Errorf("ticket %q already identifies %s %q", ticket, kind, owner.Name)
			}
		}
		// safety: lock order is always the global index first, then one session manifest.
		releaseSession, lockErr := acquireSessionLock(snapshot.ID)
		if lockErr != nil {
			return Session{}, false, lockErr
		}
		existing, loadErr := loadSession(snapshot.ID)
		if loadErr != nil {
			releaseSession()
			return Session{}, false, loadErr
		}
		if ticket != "" && existing.Ticket != "" && existing.Ticket != ticket {
			releaseSession()
			return Session{}, false, fmt.Errorf("session name %q already belongs to ticket %q", name, existing.Ticket)
		}
		changed := false
		if ticket != "" && existing.Ticket == "" {
			existing.Ticket = strings.TrimSpace(ticket)
			changed = true
		}
		if freshness != "" {
			existing.Freshness = freshness
			changed = true
		}
		if published != "" {
			existing.Published = published
			changed = true
		}
		if err := validatePolicies(existing.Freshness, existing.Published); err != nil {
			releaseSession()
			return Session{}, false, err
		}
		if changed {
			existing.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
			if err := saveSession(existing); err != nil {
				releaseSession()
				return Session{}, false, err
			}
		}
		releaseSession()
		return existing, false, nil
	}
	if owner, kind := referenceOwner(sessions, name, ""); owner != nil {
		return Session{}, false, fmt.Errorf("session name %q already identifies %s %q", name, kind, owner.Name)
	}
	if ticket != "" {
		if owner, kind := referenceOwner(sessions, ticket, ""); owner != nil {
			return Session{}, false, fmt.Errorf("ticket %q already identifies %s %q", ticket, kind, owner.Name)
		}
	}
	if freshness == "" {
		freshness = defaultFreshness()
	}
	if published == "" {
		published = defaultPublished()
	}
	if err := validatePolicies(freshness, published); err != nil {
		return Session{}, false, err
	}
	id, err := uniqueSessionID(sessions)
	if err != nil {
		return Session{}, false, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	number, err := nextSessionNumber(sessions)
	if err != nil {
		return Session{}, false, err
	}
	s := Session{
		Version: sessionSchemaVersion, ID: id, Number: number, Name: name, Ticket: ticket,
		CreatedAt: now, UpdatedAt: now, LastEnteredAt: now, Freshness: freshness, Published: published,
		Repositories: []RepositoryState{},
	}
	if err := saveSession(s); err != nil {
		return Session{}, false, err
	}
	return s, true, nil
}

// CreateWorkspace creates an opaque, human-discoverable environment. Several
// environments may reference the same work.
func CreateWorkspace(command, profile string, freshness FreshnessPolicy, published PublishedPolicy) (Session, error) {
	release, err := acquireLock("sessions.index")
	if err != nil {
		return Session{}, err
	}
	defer release()
	sessions, err := loadSessions()
	if err != nil {
		return Session{}, err
	}
	if freshness == "" {
		freshness = defaultFreshness()
	}
	if published == "" {
		published = defaultPublished()
	}
	if err := validatePolicies(freshness, published); err != nil {
		return Session{}, err
	}
	id, err := uniqueSessionID(sessions)
	if err != nil {
		return Session{}, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	number, err := nextSessionNumber(sessions)
	if err != nil {
		return Session{}, err
	}
	s := Session{
		Version: sessionSchemaVersion, ID: id, Number: number, Name: id, Profile: strings.TrimSpace(profile),
		Command: command, Status: "ready", CreatedAt: now, UpdatedAt: now, LastEnteredAt: now,
		Freshness: freshness, Published: published, Repositories: []RepositoryState{},
	}
	if err := saveSession(s); err != nil {
		return Session{}, err
	}
	return s, nil
}

func appendUnique(items []Annotation, value, now string) []Annotation {
	value = strings.TrimSpace(value)
	if value == "" {
		return items
	}
	for _, item := range items {
		if strings.EqualFold(item.Value, value) {
			return items
		}
	}
	return append(items, Annotation{Value: value, CreatedAt: now})
}

// Annotate appends searchable metadata. Notes are a journal and always append;
// ticket and pull-request references are set-like and ignore duplicates.
func Annotate(ref string, tickets, prs, notes []string) (Session, error) {
	s, err := FindSession(ref)
	if err != nil {
		return Session{}, err
	}
	release, err := acquireSessionLock(s.ID)
	if err != nil {
		return Session{}, err
	}
	defer release()
	s, err = loadSession(s.ID)
	if err != nil {
		return Session{}, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	for _, value := range tickets {
		s.Tickets = appendUnique(s.Tickets, value, now)
	}
	for _, value := range prs {
		s.PullRequests = appendUnique(s.PullRequests, value, now)
	}
	for _, value := range notes {
		if strings.TrimSpace(value) != "" {
			s.Notes = append(s.Notes, Annotation{Value: strings.TrimSpace(value), CreatedAt: now})
		}
	}
	if len(s.Tickets) > 0 {
		s.Ticket = s.Tickets[0].Value
	}
	s.UpdatedAt = now
	return s, saveSession(s)
}

// SetLinkTitles records titles for ticket and pull-request references, linking
// any reference the session does not hold yet. An empty title leaves the
// recorded one in place so a failed lookup never erases what is known.
func SetLinkTitles(ref string, tickets, prs map[string]string) (Session, error) {
	s, err := FindSession(ref)
	if err != nil {
		return Session{}, err
	}
	release, err := acquireSessionLock(s.ID)
	if err != nil {
		return Session{}, err
	}
	defer release()
	s, err = loadSession(s.ID)
	if err != nil {
		return Session{}, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	changed := false
	apply := func(items []Annotation, titles map[string]string) []Annotation {
		for value, title := range titles {
			before := len(items)
			items = appendUnique(items, value, now)
			changed = changed || len(items) != before
			title = strings.TrimSpace(title)
			for i := range items {
				if strings.EqualFold(items[i].Value, strings.TrimSpace(value)) && title != "" && items[i].Title != title {
					items[i].Title = title
					changed = true
				}
			}
		}
		return items
	}
	s.Tickets = apply(s.Tickets, tickets)
	s.PullRequests = apply(s.PullRequests, prs)
	if !changed {
		return s, nil
	}
	if s.Ticket == "" && len(s.Tickets) > 0 {
		s.Ticket = s.Tickets[0].Value
	}
	s.UpdatedAt = now
	return s, saveSession(s)
}

// RenameSession changes only the human alias; the immutable ID and number stay
// stable.
func RenameSession(ref, name string) (Session, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Session{}, fmt.Errorf("environment name is required")
	}
	s, err := FindSession(ref)
	if err != nil {
		return Session{}, err
	}
	sessions, err := ListSessions("")
	if err != nil {
		return Session{}, err
	}
	if owner, kind := referenceOwner(sessions, name, s.ID); owner != nil {
		return Session{}, fmt.Errorf("environment name %q conflicts with #%03d's %s", name, owner.Number, kind)
	}
	release, err := acquireSessionLock(s.ID)
	if err != nil {
		return Session{}, err
	}
	defer release()
	s, err = loadSession(s.ID)
	if err != nil {
		return Session{}, err
	}
	s.Name = name
	s.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	return s, saveSession(s)
}

func SetWorkspaceOptions(ref string, agent bool, hooks Hooks) (Session, error) {
	s, err := FindSession(ref)
	if err != nil {
		return Session{}, err
	}
	release, err := acquireSessionLock(s.ID)
	if err != nil {
		return Session{}, err
	}
	defer release()
	s, err = loadSession(s.ID)
	if err != nil {
		return Session{}, err
	}
	s.Agent, s.Hooks = agent, hooks
	s.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	return s, saveSession(s)
}

func SessionForPath(path string) (Session, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return Session{}, err
	}
	sessions, err := ListSessions("")
	if err != nil {
		return Session{}, err
	}
	realAbs, realErr := filepath.EvalSymlinks(abs)
	if realErr != nil {
		realAbs = abs
	}
	for _, s := range sessions {
		root := SessionPath(s.ID)
		realRoot, rootErr := filepath.EvalSymlinks(root)
		if rootErr != nil {
			realRoot = root
		}
		if pathInside(abs, root) || pathInside(realAbs, realRoot) {
			return s, nil
		}
	}
	return Session{}, fmt.Errorf("%s is not inside an xwing environment", abs)
}

func MarkEntered(ref string) (Session, error) {
	s, err := FindSession(ref)
	if err != nil {
		return Session{}, err
	}
	release, err := acquireSessionLock(s.ID)
	if err != nil {
		return Session{}, err
	}
	defer release()
	s, err = loadSession(s.ID)
	if err != nil {
		return Session{}, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	s.LastEnteredAt, s.UpdatedAt = now, now
	return s, saveSession(s)
}

func ManifestPath(ref string) (string, error) {
	s, err := FindSession(ref)
	if err != nil {
		return "", err
	}
	return manifestPath(s.ID), nil
}

func ValidateManifest(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	var s Session
	if err := decoder.Decode(&s); err != nil {
		return fmt.Errorf("validate %s: %w", path, err)
	}
	if s.ID == "" || s.Version != sessionSchemaVersion {
		return fmt.Errorf("validate %s: version %d and id are required", path, s.Version)
	}
	return validatePolicies(s.Freshness, s.Published)
}

func RecordPending(ref, name, source, branch, base string, cause error) error {
	s, err := FindSession(ref)
	if err != nil {
		return err
	}
	release, err := acquireSessionLock(s.ID)
	if err != nil {
		return err
	}
	defer release()
	s, err = loadSession(s.ID)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	p := PendingRepository{Name: name, Source: source, Branch: branch, Base: base, Error: cause.Error(), LastAttemptedAt: now}
	replaced := false
	for i := range s.PendingRepositories {
		if samePath(s.PendingRepositories[i].Source, source) {
			s.PendingRepositories[i] = p
			replaced = true
		}
	}
	if !replaced {
		s.PendingRepositories = append(s.PendingRepositories, p)
	}
	s.Status, s.UpdatedAt = "incomplete", now
	return saveSession(s)
}

func ClearPending(ref, source string) error {
	s, err := FindSession(ref)
	if err != nil {
		return err
	}
	release, err := acquireSessionLock(s.ID)
	if err != nil {
		return err
	}
	defer release()
	s, err = loadSession(s.ID)
	if err != nil {
		return err
	}
	kept := s.PendingRepositories[:0]
	for _, p := range s.PendingRepositories {
		if !samePath(p.Source, source) {
			kept = append(kept, p)
		}
	}
	s.PendingRepositories = kept
	if len(kept) == 0 {
		s.Status = "ready"
	}
	s.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	return saveSession(s)
}

func SetCopyPolicy(ref string, policy CopyPolicy) (Session, error) {
	s, err := FindSession(ref)
	if err != nil {
		return Session{}, err
	}
	release, err := acquireSessionLock(s.ID)
	if err != nil {
		return Session{}, err
	}
	defer release()
	s, err = loadSession(s.ID)
	if err != nil {
		return Session{}, err
	}
	s.Copy = policy
	s.CopyManaged = true
	s.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	return s, saveSession(s)
}

func SetRepositoryCopyPolicy(ref, source string, policy CopyPolicy) (Session, error) {
	s, err := FindSession(ref)
	if err != nil {
		return Session{}, err
	}
	release, err := acquireSessionLock(s.ID)
	if err != nil {
		return Session{}, err
	}
	defer release()
	s, err = loadSession(s.ID)
	if err != nil {
		return Session{}, err
	}
	for i := range s.Repositories {
		if samePath(s.Repositories[i].Source, source) {
			s.Repositories[i].Copy = policy
		}
	}
	s.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	return s, saveSession(s)
}

func SetRepositoryBase(ref, source, base string) (Session, error) {
	s, err := FindSession(ref)
	if err != nil {
		return Session{}, err
	}
	release, err := acquireSessionLock(s.ID)
	if err != nil {
		return Session{}, err
	}
	defer release()
	s, err = loadSession(s.ID)
	if err != nil {
		return Session{}, err
	}
	for i := range s.Repositories {
		if samePath(s.Repositories[i].Source, source) {
			if strings.TrimSpace(base) == "" {
				base = defaultBranch(source)
			}
			s.Repositories[i].Base = base
			s.Repositories[i].RemoteBase = resolveFreshBase(source, base)
		}
	}
	s.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	return s, saveSession(s)
}

// RenameRepositoryBranch renames one checked-out local branch and updates the
// owning manifest. It never pushes or deletes a remote branch.
func RenameRepositoryBranch(ref, selector, newBranch string) (Session, RepositoryState, string, error) {
	s, err := FindSession(ref)
	if err != nil {
		return Session{}, RepositoryState{}, "", err
	}
	newBranch = strings.TrimSpace(newBranch)
	if newBranch == "" {
		return Session{}, RepositoryState{}, "", fmt.Errorf("new branch name is required")
	}
	release, err := acquireSessionLock(s.ID)
	if err != nil {
		return Session{}, RepositoryState{}, "", err
	}
	defer release()
	s, err = loadSession(s.ID)
	if err != nil {
		return Session{}, RepositoryState{}, "", err
	}
	index := -1
	for i, repo := range s.Repositories {
		if strings.EqualFold(repo.Name, selector) || samePath(repo.Source, selector) || samePath(repo.Path, selector) {
			if index >= 0 {
				return Session{}, RepositoryState{}, "", fmt.Errorf("repository %q is ambiguous", selector)
			}
			index = i
		}
	}
	if index < 0 {
		return Session{}, RepositoryState{}, "", fmt.Errorf("repository %q is not part of environment #%03d", selector, s.Number)
	}
	repo := s.Repositories[index]
	if _, err := git(repo.Source, "check-ref-format", "--branch", newBranch); err != nil {
		return Session{}, RepositoryState{}, "", fmt.Errorf("invalid branch name %q", newBranch)
	}
	oldBranch := repo.Branch
	if oldBranch == newBranch {
		return s, repo, oldBranch, nil
	}
	if branchExists(repo.Source, newBranch) {
		return Session{}, RepositoryState{}, "", fmt.Errorf("branch %q already exists in %s", newBranch, repo.Name)
	}
	if current := currentBranch(repo.Path); current != oldBranch {
		return Session{}, RepositoryState{}, "", fmt.Errorf("%s currently has branch %q checked out; manifest expected %q", repo.Name, current, oldBranch)
	}
	if _, err := git(repo.Path, "branch", "-m", newBranch); err != nil {
		return Session{}, RepositoryState{}, "", fmt.Errorf("rename %s branch: %w", repo.Name, err)
	}
	s.Repositories[index].Branch = newBranch
	s.Repositories[index] = inspectRepository(s.Repositories[index])
	s.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if err := saveSession(s); err != nil {
		if _, rollbackErr := git(repo.Path, "branch", "-m", oldBranch); rollbackErr != nil {
			return Session{}, RepositoryState{}, "", fmt.Errorf("save renamed branch: %w (git rollback also failed: %w)", err, rollbackErr)
		}
		return Session{}, RepositoryState{}, "", fmt.Errorf("save renamed branch: %w (git rename rolled back)", err)
	}
	return s, s.Repositories[index], oldBranch, nil
}

// ArchiveSession dehydrates an environment in place and removes it from the
// active search set without deleting branches, working files, or scratch.
func ArchiveSession(ref string) (Session, error) {
	s, release, err := lockLoadedSession(ref)
	if err != nil {
		return Session{}, err
	}
	defer release()
	return archiveSessionLocked(s)
}

func archiveSessionLocked(s Session) (Session, error) {
	return archiveSessionModeLocked(s, true)
}

func archiveSessionModeLocked(s Session, allowSnapshot bool) (Session, error) {
	if err := GuardHolds(s.ID); err != nil {
		return Session{}, err
	}
	if s.Status == "archived" {
		return Session{}, fmt.Errorf("environment #%03d is already archived", s.Number)
	}
	s.Repositories = append([]RepositoryState(nil), s.Repositories...)
	s.References = append([]RepositoryState(nil), s.References...)
	releaseCandidates, err := guardCandidateLifecycle(s)
	if err != nil {
		return Session{}, err
	}
	defer releaseCandidates()
	root := SessionStoragePath(s)
	extra, err := archiveExtraEntries(s, root)
	if err != nil {
		return Session{}, err
	}
	for _, name := range extra {
		if reservesSnapshotsName(name) {
			allowSnapshot = false
			break
		}
	}
	if allowSnapshot {
		for _, repo := range sessionWorktrees(s) {
			if reservesSnapshotsName(filepath.Base(filepath.Clean(repo.Path))) {
				allowSnapshot = false
				break
			}
		}
	}
	if err := ensureExchangeRoot(root); err != nil {
		return Session{}, err
	}
	if err := validateScratchRoot(root); err != nil {
		return Session{}, err
	}
	for _, repos := range [][]RepositoryState{s.Repositories, s.References} {
		for _, repo := range repos {
			if err := checkWorktreeArchivable(repo); err != nil {
				return Session{}, err
			}
		}
	}
	type snapshottedWorktree struct {
		groupIdx       int
		repoIdx        int
		repo           RepositoryState
		source         string
		oldPath        string
		ignoredEntries []string
		fingerprint    string
	}
	var createdRefs []pinnedArchiveRef
	var relocated []relocatedArchiveWorktree
	var snapshotted []snapshottedWorktree
	createdSnapshotDir := false
	usedKeys := map[string]bool{}
	for groupIdx, repos := range [][]RepositoryState{s.Repositories, s.References} {
		isReference := groupIdx == 1
		for i := range repos {
			origRepo := repos[i]
			oldPath := origRepo.Path
			if isRetainedOwnedWorktree(root, origRepo) {
				if err := pruneArchiveCaches(origRepo); err != nil {
					return Session{}, rollbackInPlaceArchive(root, createdRefs, relocated, createdSnapshotDir, fmt.Errorf("drop caches for %s: %w", origRepo.Name, err))
				}
			}
			if allowSnapshot {
				if links, ok := canSnapshotWorktree(origRepo); ok {
					key := archiveSnapshotKey(oldPath, isReference)
					if usedKeys[key] {
						return Session{}, rollbackInPlaceArchive(root, createdRefs, relocated, createdSnapshotDir, fmt.Errorf("archive snapshot key collision for %s (%s)", origRepo.Name, key))
					}
					usedKeys[key] = true
					updated, fingerprint, createdDir, err := captureWorktreeSnapshot(s.ID, root, key, origRepo, isReference, links, &createdRefs)
					if createdDir {
						createdSnapshotDir = true
					}
					if err != nil {
						return Session{}, rollbackInPlaceArchive(root, createdRefs, relocated, createdSnapshotDir, err)
					}
					if createdDir {
						s.HasOwnedSnapshots = true
					}
					repos[i] = updated
					snapshotted = append(snapshotted, snapshottedWorktree{
						groupIdx:       groupIdx,
						repoIdx:        i,
						repo:           origRepo,
						source:         origRepo.Source,
						oldPath:        oldPath,
						ignoredEntries: links,
						fingerprint:    fingerprint,
					})
					continue
				}
			}
			if !pathInside(oldPath, root) {
				dest := filepath.Join(root, filepath.Base(oldPath))
				if err := deleteContained(root, dest, true); err != nil {
					return Session{}, rollbackInPlaceArchive(root, createdRefs, relocated, createdSnapshotDir, err)
				}
				if _, statErr := os.Lstat(dest); statErr == nil {
					return Session{}, rollbackInPlaceArchive(root, createdRefs, relocated, createdSnapshotDir, fmt.Errorf("cannot relocate %s to occupied path %s", origRepo.Name, dest))
				} else if !os.IsNotExist(statErr) {
					return Session{}, rollbackInPlaceArchive(root, createdRefs, relocated, createdSnapshotDir, statErr)
				}
				if _, moveErr := git(origRepo.Source, "worktree", "move", oldPath, dest); moveErr != nil {
					return Session{}, rollbackInPlaceArchive(root, createdRefs, relocated, createdSnapshotDir, fmt.Errorf("relocate %s into archive: %w", origRepo.Name, moveErr))
				}
				relocated = append(relocated, relocatedArchiveWorktree{source: origRepo.Source, from: oldPath, to: dest})
				repos[i].Path = dest
			}
		}
	}
	s.Status = "archived"
	s.Path = root
	s.ExchangePath = filepath.Join(root, ".exchange")
	s.EvidencePath = ResolveSessionEvidencePath(s.ID)
	s.ScratchPath = filepath.Join(root, EnvScratchDirName)
	s.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	s.ArchivedAt = s.UpdatedAt
	if err := writeSessionManifest(s, root); err != nil {
		return Session{}, rollbackInPlaceArchive(root, createdRefs, relocated, createdSnapshotDir, err)
	}
	_ = os.Remove(filepath.Join(root, "environment.json"))
	revertUnremoved := func(fromIdx int) {
		for j := fromIdx; j < len(snapshotted); j++ {
			wt := snapshotted[j]
			targetSlice := s.Repositories
			if wt.groupIdx == 1 {
				targetSlice = s.References
			}
			if ref := targetSlice[wt.repoIdx].ArchiveRef; ref != "" {
				_ = deleteArchiveRef(wt.source, ref)
			}
			if snapDir := targetSlice[wt.repoIdx].ArchiveSnapshotDir; snapDir != "" {
				_ = os.RemoveAll(filepath.Join(root, archiveSnapshotsDir, snapDir))
			}
			targetSlice[wt.repoIdx].ArchiveSnapshot = false
			targetSlice[wt.repoIdx].ArchiveRef = ""
			targetSlice[wt.repoIdx].ArchiveDirty = false
			targetSlice[wt.repoIdx].ArchiveSnapshotDir = ""
			targetSlice[wt.repoIdx].Path = wt.oldPath
		}
		anySnapDir := false
		for _, repo := range sessionWorktrees(s) {
			if repo.ArchiveSnapshot && repo.ArchiveSnapshotDir != "" {
				anySnapDir = true
				break
			}
		}
		if !anySnapDir && createdSnapshotDir {
			_ = os.RemoveAll(filepath.Join(root, archiveSnapshotsDir))
			s.HasOwnedSnapshots = false
		}
		_ = writeSessionManifest(s, root)
	}
	for idx, wt := range snapshotted {
		linksAfter, stillEligible := canSnapshotWorktree(wt.repo)
		if !stillEligible || !slices.Equal(linksAfter, wt.ignoredEntries) {
			revertUnremoved(idx)
			return s, fmt.Errorf("archive saved at %s; worktree %s changed during archive snapshot; preserved on disk for recovery", root, wt.oldPath)
		}
		curFingerprint, fpErr := snapshotContentFingerprint(wt.oldPath, linksAfter)
		if fpErr != nil || curFingerprint != wt.fingerprint {
			revertUnremoved(idx)
			return s, fmt.Errorf("archive saved at %s; worktree %s changed during archive snapshot; preserved on disk for recovery", root, wt.oldPath)
		}
		if _, rmErr := git(wt.source, "worktree", "remove", "--force", wt.oldPath); rmErr != nil {
			// safety: Git may have deleted part of the worktree before failing, so its
			// snapshot is dropped only when the worktree still holds everything it saved.
			if after, err := snapshotContentFingerprint(wt.oldPath, wt.ignoredEntries); err == nil && after == wt.fingerprint {
				revertUnremoved(idx)
				return s, fmt.Errorf("archive saved at %s; remove snapshotted worktree %s: %w", root, wt.oldPath, rmErr)
			}
			revertUnremoved(idx + 1)
			return s, fmt.Errorf("archive saved at %s; removing worktree %s failed partway, so its archive snapshot holds the work: remove what is left of the worktree and run git worktree prune in %s, then restore: %w", root, wt.oldPath, wt.source, rmErr)
		}
	}
	dropArchivedInstalls(s)
	if _, _, pruneErr := PruneArchivedEvidence(s.ID, ArchiveEvidenceMaxBytes); pruneErr != nil {
		_, _ = RecordEvent(s.ID, "evidence.prune_failed", "", map[string]string{"error": pruneErr.Error()})
	}
	return s, nil
}

// ListArchived returns every archived environment stored in place under ~/.xwing/envs.
func ListArchived() ([]Session, error) {
	sessions, unreadable, err := scanArchives()
	if err == nil {
		err = firstManifestError(unreadable)
	}
	if err != nil {
		return nil, err
	}
	return append([]Session{}, sessions...), nil
}

func scanArchives() ([]Session, []Unreadable, error) {
	_, inPlace, envUnreadable, err := scanEnvRoots()
	if err != nil {
		return nil, nil, err
	}
	return inPlace, envUnreadable, nil
}

func resolveArchiveForRestore(ref string) (id, archiveRoot string, err error) {
	trimmed := strings.TrimSpace(ref)
	candidateID := strings.TrimPrefix(trimmed, "id:")
	if candidateID != "" && candidateID != "." && candidateID != ".." && filepath.Base(candidateID) == candidateID {
		inPlaceRoot := SessionPath(candidateID)
		if s, loadErr := loadSessionAt(inPlaceRoot); loadErr == nil && s.ID == candidateID {
			if s.Status != "archived" {
				return "", "", fmt.Errorf("environment #%03d is not archived", s.Number)
			}
			return s.ID, inPlaceRoot, nil
		} else if loadErr != nil && !os.IsNotExist(loadErr) {
			return "", "", loadErr
		}
	}
	archives, listErr := ListArchived()
	if listErr == nil {
		numberRef := strings.TrimPrefix(trimmed, "#")
		var matches []Session
		for _, archived := range archives {
			if candidateID == archived.ID || trimmed == archived.Name || (archived.Ticket != "" && trimmed == archived.Ticket) || numberRef == strconv.Itoa(archived.Number) {
				matches = append(matches, archived)
			}
		}
		if len(matches) == 1 {
			m := matches[0]
			return m.ID, SessionStoragePath(m), nil
		}
		if len(matches) > 1 {
			return "", "", fmt.Errorf("archived environment reference %q is ambiguous; use its ID", ref)
		}
	}
	return "", "", &os.PathError{Op: "open", Path: filepath.Join(SessionsRoot(), candidateID, ".xwing"), Err: os.ErrNotExist}
}

func RestoreSession(id string) (Session, error) {
	resolvedID, archiveRoot, err := resolveArchiveForRestore(id)
	if err != nil {
		return Session{}, err
	}
	release, err := acquireSessionLock(resolvedID)
	if err != nil {
		return Session{}, err
	}
	defer release()
	s, err := loadSessionAt(archiveRoot)
	if err != nil {
		return Session{}, err
	}
	if s.ID != resolvedID {
		return Session{}, fmt.Errorf("archive identity mismatch at %s", archiveRoot)
	}
	if s.Status != "archived" {
		return Session{}, fmt.Errorf("environment #%03d is not archived", s.Number)
	}
	if err := validateDeleteRoot(s, archiveRoot); err != nil {
		return Session{}, err
	}
	return restoreInPlaceSessionLocked(archiveRoot, s)
}

func isRetainedOwnedWorktree(archiveRoot string, repo RepositoryState) bool {
	if err := ownedArchiveWorktree(archiveRoot, repo.Path); err != nil {
		return false
	}
	source, err := mainCheckout(repo.Path)
	return err == nil && !samePath(source, repo.Path) && samePath(source, repo.Source)
}

func restoreInPlaceSessionLocked(archiveRoot string, s Session) (Session, error) {
	releaseCandidates, err := guardCandidateLifecycle(s)
	if err != nil {
		return Session{}, err
	}
	defer releaseCandidates()
	ownedSnapshots := hasOwnedArchiveSnapshots(s, archiveRoot)
	for _, repo := range sessionWorktrees(s) {
		if err := deleteContained(archiveRoot, repo.Path, true); err != nil {
			return Session{}, err
		}
		if !filepath.IsAbs(repo.Source) || pathInside(repo.Source, archiveRoot) || samePath(repo.Source, archiveRoot) {
			return Session{}, fmt.Errorf("%s has unsafe source path", repo.Name)
		}
		if _, err := validateArchiveSnapshotPayloads(archiveRoot, repo); err != nil {
			return Session{}, err
		}
	}
	if _, err := archiveExtraEntries(s, archiveRoot); err != nil {
		return Session{}, err
	}
	retainedWorktrees := map[string]bool{}
	for _, repo := range sessionWorktrees(s) {
		if !repo.ArchiveSnapshot {
			continue
		}
		if _, err := os.Lstat(repo.Path); err == nil {
			if isRetainedOwnedWorktree(archiveRoot, repo) {
				retainedWorktrees[repo.Path] = true
				continue
			}
			return Session{}, fmt.Errorf("cannot restore worktree %s to occupied path %s", repo.Name, repo.Path)
		} else if !os.IsNotExist(err) {
			return Session{}, err
		}
	}
	var refsToDelete []pinnedArchiveRef
	type restoredSnapshot struct {
		source string
		path   string
	}
	var restoredSnapshots []restoredSnapshot
	rollback := func(cause error) error {
		failures := []error{cause}
		for i := len(restoredSnapshots) - 1; i >= 0; i-- {
			wt := restoredSnapshots[i]
			if _, err := git(wt.source, "worktree", "remove", "--force", wt.path); err != nil {
				failures = append(failures, fmt.Errorf("restore rollback for snapshot worktree %s: %w", wt.path, err))
			}
		}
		return errors.Join(failures...)
	}
	for groupIdx, repos := range [][]RepositoryState{s.Repositories, s.References} {
		isReference := groupIdx == 1
		for i := range repos {
			if !repos[i].ArchiveSnapshot {
				continue
			}
			if retainedWorktrees[repos[i].Path] {
				if repos[i].ArchiveRef != "" {
					refsToDelete = append(refsToDelete, pinnedArchiveRef{source: repos[i].Source, ref: repos[i].ArchiveRef})
				}
				if !isReference {
					repos[i].Branch = currentBranch(repos[i].Path)
				}
				repos[i].ArchiveSnapshot = false
				repos[i].ArchiveRef = ""
				repos[i].ArchiveDirty = false
				repos[i].ArchiveSnapshotDir = ""
				continue
			}
			if err := ensureNoSymlinkParent(archiveRoot, filepath.Dir(repos[i].Path)); err != nil {
				return Session{}, rollback(err)
			}
			restoredBranch, err := restoreWorktreeSnapshot(archiveRoot, repos[i], repos[i].Path)
			if err != nil {
				if _, statErr := os.Lstat(repos[i].Path); statErr == nil {
					restoredSnapshots = append(restoredSnapshots, restoredSnapshot{source: repos[i].Source, path: repos[i].Path})
				}
				return Session{}, rollback(err)
			}
			restoredSnapshots = append(restoredSnapshots, restoredSnapshot{source: repos[i].Source, path: repos[i].Path})
			if repos[i].ArchiveRef != "" {
				refsToDelete = append(refsToDelete, pinnedArchiveRef{source: repos[i].Source, ref: repos[i].ArchiveRef})
			}
			repos[i].Branch = restoredBranch
			repos[i].ArchiveSnapshot = false
			repos[i].ArchiveRef = ""
			repos[i].ArchiveDirty = false
			repos[i].ArchiveSnapshotDir = ""
		}
	}
	s.Status = "ready"
	s.ArchivedAt = ""
	s.HasOwnedSnapshots = false
	s.Path = archiveRoot
	s.ExchangePath = filepath.Join(archiveRoot, ".exchange")
	s.EvidencePath = ResolveSessionEvidencePath(s.ID)
	s.ScratchPath = filepath.Join(archiveRoot, EnvScratchDirName)
	s.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if err := saveSession(s); err != nil {
		return Session{}, rollback(fmt.Errorf("save restored session: %w", err))
	}
	for _, pinned := range refsToDelete {
		_ = deleteArchiveRef(pinned.source, pinned.ref)
	}
	if ownedSnapshots {
		if err := os.RemoveAll(filepath.Join(archiveRoot, archiveSnapshotsDir)); err != nil {
			return Session{}, err
		}
	}
	return s, nil
}

// referenceOwner returns another session whose ID, prefix, name, or ticket
// claims ref; aliases owned by exceptID are harmless.
func referenceOwner(sessions []Session, ref, exceptID string) (*Session, string) {
	for i := range sessions {
		if sessions[i].ID == exceptID {
			continue
		}
		if strings.HasPrefix(sessions[i].ID, ref) {
			return &sessions[i], "session ID or prefix"
		}
		if sessions[i].Name == ref {
			return &sessions[i], "session name"
		}
		if sessions[i].Ticket != "" && sessions[i].Ticket == ref {
			return &sessions[i], "ticket"
		}
	}
	return nil, ""
}

// FindSession resolves a unique ID, ID prefix, name, or ticket. Cross-session
// alias collisions fail closed. When xwing runs under an AI agent, the resolved
// environment records that agent's presence once, best effort, so commands that
// target an environment from outside its directory still attribute the agent.
func FindSession(ref string) (Session, error) {
	s, err := LookupSession(ref)
	if err == nil {
		_ = recordAgentPresence(s.ID, DetectAgent(os.Getenv))
	}
	return s, err
}

// LookupSession resolves a reference like FindSession without recording agent
// presence. Maintenance and diagnostics use it because inspecting an
// environment is not an agent working in it.
func LookupSession(ref string) (Session, error) {
	return InspectSession(ref)
}

// InspectSession resolves persisted session identity without migrating or creating state.
func InspectSession(ref string) (Session, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return Session{}, fmt.Errorf("session id, name, or ticket is required")
	}
	// safety: id: skips the catalog scan for callers that already hold an immutable identity.
	if id, ok := strings.CutPrefix(ref, "id:"); ok {
		s, err := loadSession(id)
		if err != nil || s.ID != id || s.Status == "archived" {
			return Session{}, fmt.Errorf("session %q not found", id)
		}
		return s, nil
	}
	numberRef := strings.TrimPrefix(ref, "#")
	sessions, err := loadSessions()
	if err != nil {
		return Session{}, err
	}
	matches := make(map[string]Session)
	for _, s := range sessions {
		if s.ID == ref || s.Name == ref || (s.Ticket != "" && s.Ticket == ref) {
			matches[s.ID] = s
		}
	}
	if len(matches) == 1 {
		for _, match := range matches {
			return match, nil
		}
	}
	if len(matches) > 1 {
		return Session{}, fmt.Errorf("session reference %q is ambiguous", ref)
	}
	wantedNumber, numberErr := strconv.Atoi(numberRef)
	if numberErr == nil {
		for _, s := range sessions {
			if s.Number == wantedNumber {
				matches[s.ID] = s
			}
		}
		if len(matches) == 1 {
			for _, match := range matches {
				return match, nil
			}
		}
		if len(matches) > 1 {
			return Session{}, fmt.Errorf("environment number %q is ambiguous", ref)
		}
	}
	for _, s := range sessions {
		if strings.HasPrefix(s.ID, ref) {
			matches[s.ID] = s
		}
	}
	if len(matches) == 1 {
		for _, match := range matches {
			return match, nil
		}
	}
	if len(matches) > 1 {
		return Session{}, fmt.Errorf("session reference %q is ambiguous", ref)
	}
	return Session{}, fmt.Errorf("session %q not found", ref)
}

// ListSessions returns all sessions, optionally restricted to sessions that
// contain the repository enclosing repoArg.
func ListSessions(repoArg string) ([]Session, error) {
	if strings.TrimSpace(repoArg) == "" {
		return loadSessions()
	}
	sessions, err := discoverSessions(func() error { return nil }, func() (func(), error) {
		return acquireLock("sessions.index")
	})
	if err != nil {
		return sessions, err
	}
	source, _, err := ResolveRepo(repoArg)
	if err != nil {
		return nil, err
	}
	var matches []Session
	for _, s := range sessions {
		for _, repo := range sessionWorktrees(s) {
			if samePath(repo.Source, source) || pathInside(repoArg, repo.Path) {
				matches = append(matches, s)
				break
			}
		}
	}
	return matches, nil
}

// RemoveSession retires a whole session: every repository worktree it holds, its
// manifest, and its directory. Each branch the repository's merge target already
// contains is deleted too, unless keepBranch is set. The removed worktrees are
// returned so the caller can release their tool pins.
func RemoveSession(ref string, force, keepBranch bool) (Session, []Entry, error) {
	s, release, err := lockLoadedSession(ref)
	if err != nil {
		return Session{}, nil, err
	}
	defer release()
	return removeSessionLocked(s, force, keepBranch)
}

func removeSessionLocked(s Session, force, keepBranch bool) (Session, []Entry, error) {
	if s.Status == "archived" {
		return Session{}, nil, fmt.Errorf("environment #%03d is archived; restore it first", s.Number)
	}
	if err := GuardHolds(s.ID); err != nil {
		return Session{}, nil, err
	}
	releaseCandidates, err := guardCandidateLifecycle(s)
	if err != nil {
		return Session{}, nil, err
	}
	defer releaseCandidates()
	removed, err := removeSessionWorktrees(s, force, keepBranch)
	if err != nil {
		return Session{}, nil, err
	}
	if err := os.RemoveAll(SessionStoragePath(s)); err != nil {
		return Session{}, nil, fmt.Errorf("remove session directory %s: %w", SessionStoragePath(s), err)
	}
	if err := removeSessionEvidence(s.ID); err != nil {
		return Session{}, nil, fmt.Errorf("remove session evidence %s: %w", SessionEvidencePath(s.ID), err)
	}
	return s, removed, nil
}

// lockLoadedSession resolves a reference, takes the session's lock, and returns
// the manifest as it stands under that lock.
func lockLoadedSession(ref string) (Session, func(), error) {
	return lockResolvedSession(FindSession, ref)
}

func lockResolvedSession(resolve func(string) (Session, error), ref string) (Session, func(), error) {
	s, err := resolve(ref)
	if err != nil {
		return Session{}, nil, err
	}
	release, err := acquireSessionLock(s.ID)
	if err != nil {
		return Session{}, nil, err
	}
	s, err = loadSession(s.ID)
	if err != nil {
		release()
		return Session{}, nil, err
	}
	if s.Status == "archived" {
		release()
		return Session{}, nil, fmt.Errorf("environment #%03d is archived; restore it first", s.Number)
	}
	return s, release, nil
}

// removeSessionWorktrees removes every worktree a session holds, recorded or
// stray, and leaves the session directory in place for the caller to delete or
// archive. The removed worktrees are returned so the caller can release their
// tool pins.
func removeSessionWorktrees(s Session, force, keepBranch bool) ([]Entry, error) {
	if err := guardReferenceRemoval(s); err != nil {
		return nil, err
	}
	// safety: a worktree exists in git the moment worktree add returns, so a process that
	// died before the manifest write leaves one the manifest does not name.
	stray, err := strayWorktrees(s)
	if err != nil {
		return nil, err
	}
	for _, orphan := range stray {
		if err := guardDetachedStray(orphan); err != nil {
			return nil, err
		}
	}
	// safety: a partial removal driven by one dirty repository would be worse than the orphan.
	if !force {
		paths := make([]string, 0, len(s.Repositories)+len(stray))
		sources := make(map[string]string, len(s.Repositories))
		for _, repo := range sessionWorktrees(s) {
			paths = append(paths, repo.Path)
			sources[repo.Path] = repo.Source
		}
		for _, orphan := range stray {
			paths = append(paths, orphan.Path)
		}
		for _, path := range paths {
			if _, statErr := os.Stat(path); statErr != nil {
				continue
			}
			if orphanedCheckout(path) {
				return nil, orphanError(path, sources[path])
			}
			clean, cleanErr := worktreeClean(path)
			if cleanErr != nil {
				return nil, cleanErr
			}
			if !clean {
				return nil, fmt.Errorf("%s has uncommitted changes; commit them or pass --force to discard", path)
			}
		}
	}
	removed := make([]Entry, 0, len(s.Repositories))
	for _, repo := range sessionWorktrees(s) {
		entry := Entry{
			Path: repo.Path, Repo: repo.Name, Branch: repo.Branch, Head: shortHead(repo.Path),
			SessionID: s.ID, SessionName: s.Name, Ticket: s.Ticket,
		}
		if _, statErr := os.Stat(repo.Path); statErr != nil {
			removed = append(removed, entry)
			continue
		}
		if orphanedCheckout(repo.Path) {
			if !force {
				return nil, orphanError(repo.Path, repo.Source)
			}
			if err := os.RemoveAll(repo.Path); err != nil {
				return nil, fmt.Errorf("delete orphaned checkout %s: %w", repo.Path, err)
			}
			removed = append(removed, entry)
			continue
		}
		from, checkoutErr := mainCheckout(repo.Path)
		if checkoutErr != nil {
			return nil, checkoutErr
		}
		if gitErr := removeWorktree(from, repo.Path, force); gitErr != nil {
			return nil, gitErr
		}
		_, _ = git(from, "worktree", "prune")
		entry.BranchFate = releaseBranch(from, repo.Branch, keepBranch)
		removed = append(removed, entry)
	}
	// safety: unregister last: nothing pinned tools to these, but their git metadata has to
	// go or the branch they hold stays unavailable.
	for _, orphan := range stray {
		if err := discardWorktree(orphan.Source, orphan.Path); err != nil {
			return nil, err
		}
	}
	return removed, nil
}

// strayWorktree is a worktree inside a session's directory that its manifest
// does not name.
type strayWorktree struct{ Path, Source string }

// strayWorktrees finds the worktrees a session holds in git but never recorded.
func strayWorktrees(s Session) ([]strayWorktree, error) {
	recorded := make(map[string]bool, len(s.Repositories))
	for _, repo := range sessionWorktrees(s) {
		recorded[filepath.Clean(repo.Path)] = true
	}
	var stray []strayWorktree
	storageRoot := sessionStorageRoot(s)
	for _, root := range []string{storageRoot, filepath.Join(storageRoot, "worktrees")} {
		entries, err := os.ReadDir(root)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read session %s worktrees: %w", s.ID, err)
		}
		for _, entry := range entries {
			if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") || root == storageRoot && entry.Name() == "worktrees" {
				continue
			}
			path := filepath.Join(root, entry.Name())
			if recorded[filepath.Clean(path)] {
				continue
			}
			source, checkoutErr := mainCheckout(path)
			if checkoutErr != nil {
				continue
			}
			stray = append(stray, strayWorktree{Path: path, Source: source})
		}
	}
	return stray, nil
}

// The source repository keeps the worktree's metadata and refuses to check that
// branch out elsewhere until the registration is gone.
func discardWorktree(source, path string) error {
	if err := removeWorktree(source, path, true); err != nil {
		if _, statErr := os.Stat(path); statErr == nil {
			return fmt.Errorf("unregister worktree %s: %w", path, err)
		}
	}
	_, _ = git(source, "worktree", "prune")
	return nil
}

// AddRepository adds a worktree without a configured dependency policy.
func AddRepository(ref, repoArg, branch, base string) (Session, Result, error) {
	return addRepository(ref, repoArg, branch, base, nil, false, false)
}

// AddRepositoryWithDependencies records each declared package root on the
// session and materializes them only when install is true.
func AddRepositoryWithDependencies(ref, repoArg, branch, base string, dependencies []DependencySpec, install bool) (Session, Result, error) {
	return addRepository(ref, repoArg, branch, base, dependencies, true, install)
}

// addRepository fetches before a new branch is based and retains a usable
// stale checkout when the network is unavailable.
func addRepository(ref, repoArg, branch, base string, dependencies []DependencySpec, dependenciesConfigured, installDependencies bool) (Session, Result, error) {
	s, err := FindSession(ref)
	if err != nil {
		return Session{}, Result{}, err
	}
	release, err := acquireSessionLock(s.ID)
	if err != nil {
		return Session{}, Result{}, err
	}
	defer release()
	s, err = loadSession(s.ID)
	if err != nil {
		return Session{}, Result{}, err
	}
	repoPath, repoName, err := ResolveRepo(repoArg)
	if err != nil {
		return Session{}, Result{}, err
	}
	if strings.TrimSpace(branch) == "" {
		branch = s.Name
	}
	for i := range s.Repositories {
		if samePath(s.Repositories[i].Source, repoPath) {
			if dependenciesConfigured {
				states, normalizeErr := configuredDependencyStates(s.Repositories[i].Dependencies, dependencies)
				if normalizeErr != nil {
					return Session{}, Result{}, normalizeErr
				}
				s.Repositories[i].Dependencies = states
			}
			if err := os.MkdirAll(s.Repositories[i].State, 0o755); err != nil {
				return Session{}, Result{}, err
			}
			fresh, err := refreshRepository(s, s.Repositories[i])
			if err != nil {
				return Session{}, Result{}, err
			}
			if installDependencies {
				_ = refreshDependenciesAndInspect(&fresh)
			} else {
				fresh = inspectDependencies(fresh)
			}
			s.Repositories[i] = fresh
			if err := saveSession(s); err != nil {
				return Session{}, Result{}, err
			}
			return s, resultFromRepository(s, fresh, false, nil, installDependencies), nil
		}
	}

	for i, reference := range s.References {
		if samePath(reference.Source, repoPath) {
			return promoteReference(s, i, branch, base, dependencies, dependenciesConfigured, installDependencies)
		}
	}

	if err := ValidateTaskBranch(repoPath, branch); err != nil {
		return Session{}, Result{}, err
	}
	repoState := RepositoryState{Name: repoName, Source: repoPath, Branch: branch, Base: base}
	if dependenciesConfigured {
		repoState.Dependencies, err = normalizeDependencySpecs(dependencies)
		if err != nil {
			return Session{}, Result{}, err
		}
	}
	fetchRepository(&repoState)
	if repoState.Base == "" {
		repoState.Base = defaultBranch(repoPath)
	}
	repoState.RemoteBase = resolveFreshBase(repoPath, repoState.Base)
	existingBranch := branchExists(repoPath, branch)
	start, unpushed := repoState.RemoteBase, 0
	if !existingBranch {
		start, unpushed, err = newBranchStart(repoPath, repoName, repoState.Base, repoState.RemoteBase)
		if err != nil {
			return Session{}, Result{}, err
		}
	}
	if rev, revErr := git(repoPath, "rev-parse", start); revErr == nil {
		repoState.BaseRevision = rev
	} else {
		return Session{}, Result{}, fmt.Errorf("base %q does not resolve in %s", start, repoName)
	}

	slotName := repositorySlotName(s, repoName, repoPath)
	if strings.Contains(SessionPath(s.ID), string(filepath.Separator)+"sessions"+string(filepath.Separator)) {
		repoState.Path = filepath.Join(SessionPath(s.ID), "worktrees", slotName)
		repoState.State = filepath.Join(SessionPath(s.ID), "state", slotName)
	} else {
		repoState.Path = filepath.Join(SessionPath(s.ID), slotName)
		repoState.State = filepath.Join(SessionPath(s.ID), ".state", slotName)
	}
	if err := os.MkdirAll(filepath.Dir(repoState.Path), 0o755); err != nil {
		return Session{}, Result{}, err
	}
	if err := os.MkdirAll(repoState.State, 0o755); err != nil {
		return Session{}, Result{}, err
	}
	created := false
	// safety: a worktree this call created holds its branch checked out, and every failure
	// below happens before the manifest names it.
	rollback := func(cause error) error {
		if !created {
			return cause
		}
		if undoErr := discardWorktree(repoPath, repoState.Path); undoErr != nil {
			return fmt.Errorf("%w (rolling the new %s worktree back also failed: %w)", cause, repoName, undoErr)
		}
		// safety: a branch this call forked must go too, or a caller deriving a free name would
		// step past it and push the retry onto a different branch.
		if !existingBranch {
			_, _ = git(repoPath, "branch", "-D", branch)
		}
		_ = os.RemoveAll(repoState.Path)
		_ = os.RemoveAll(repoState.State)
		return cause
	}
	if _, statErr := os.Stat(repoState.Path); os.IsNotExist(statErr) {
		if existingBranch {
			_, err = git(repoPath, "worktree", "add", repoState.Path, branch)
		} else {
			_, err = git(repoPath, "worktree", "add", "-b", branch, repoState.Path, start)
		}
		created = true
		// safety: a failed add can still leave its branch, registration and a locked,
		// half-checked-out directory.
		if err != nil {
			return Session{}, Result{}, rollback(err)
		}
	} else if statErr != nil {
		return Session{}, Result{}, statErr
	} else if currentBranch(repoState.Path) != branch {
		return Session{}, Result{}, fmt.Errorf("%s exists but is not the %q worktree", repoState.Path, branch)
	}
	if addRepositoryAfterWorktreeForTest != nil {
		if hookErr := addRepositoryAfterWorktreeForTest(); hookErr != nil {
			return Session{}, Result{}, rollback(hookErr)
		}
	}
	var wired []string
	if !s.CopyManaged {
		var wireErr error
		wired, wireErr = wireEnv(repoPath, repoState.Path)
		if wireErr != nil {
			return Session{}, Result{}, rollback(wireErr)
		}
	}
	repoState = inspectRepository(repoState)
	if repoState.Stale {
		repoState.RefreshResult = "offline-created"
		repoState.RefreshReason = "remote fetch failed; used last known base"
	} else {
		repoState.RefreshResult = "created"
	}
	if unpushed > 0 {
		note := unpushedNote(repoState.Base, unpushed, repoState.RemoteBase)
		if repoState.RefreshReason != "" {
			note = repoState.RefreshReason + "; " + note
		}
		repoState.RefreshReason = note
	}
	if existingBranch && !repoState.Stale {
		refreshed, refreshErr := refreshRepository(s, repoState)
		if refreshErr != nil {
			return Session{}, Result{}, rollback(refreshErr)
		}
		repoState = refreshed
	}
	if installDependencies {
		// safety: materialize dependencies only after reconciliation so the receipt describes the
		// checkout returned. Setup is best-effort: a missing toolchain must not delete an
		// otherwise usable checkout.
		_ = refreshDependenciesAndInspect(&repoState)
	} else {
		repoState = inspectDependencies(repoState)
	}
	s.Repositories = append(s.Repositories, repoState)
	s.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	sortRepositories(s.Repositories)
	if err := saveSession(s); err != nil {
		return Session{}, Result{}, rollback(err)
	}
	return s, resultFromRepository(s, repoState, created, wired, installDependencies), nil
}

// addRepositoryAfterWorktreeForTest fires between worktree creation and the
// manifest write. Only a test sets it.
var addRepositoryAfterWorktreeForTest func() error

// RefreshSession applies the session policy to each repository. An offline remote
// is recorded, not fatal.
// declaredFor matches a repository source against the configured declarations,
// comparing paths the way the rest of the package does so a symlinked or
// differently spelled checkout still matches.
func declaredFor(declared map[string][]DependencySpec, source string) ([]DependencySpec, bool) {
	if len(declared) == 0 {
		return nil, false
	}
	if specs, ok := declared[source]; ok {
		return specs, true
	}
	for candidate, specs := range declared {
		if samePath(candidate, source) {
			return specs, true
		}
	}
	return nil, false
}

// RefreshSession refreshes every repository and reconciles its declared
// dependencies. declared carries the dependency declarations currently
// configured for a repository source, so a declaration that changed since the
// environment was created is adopted here rather than leaving the environment
// pinned to the manager it was created with. A source absent from declared
// keeps the declarations already recorded.
func RefreshSession(ref string, declared map[string][]DependencySpec) (Session, error) {
	return refreshSession(ref, declared, true)
}

// RefreshSessionWithoutInstall refreshes every repository's Git state and
// adopts updated dependency declarations without running package-manager installs.
func RefreshSessionWithoutInstall(ref string, declared map[string][]DependencySpec) (Session, error) {
	return refreshSession(ref, declared, false)
}

func refreshSession(ref string, declared map[string][]DependencySpec, installDependencies bool) (Session, error) {
	s, err := FindSession(ref)
	if err != nil {
		return Session{}, err
	}
	release, err := acquireSessionLock(s.ID)
	if err != nil {
		return Session{}, err
	}
	defer release()
	s, err = loadSession(s.ID)
	if err != nil {
		return Session{}, err
	}
	var dependencyFailures []string
	for i, repo := range s.Repositories {
		if specs, ok := declaredFor(declared, repo.Source); ok {
			states, normalizeErr := configuredDependencyStates(repo.Dependencies, specs)
			if normalizeErr != nil {
				return s, normalizeErr
			}
			repo.Dependencies = states
			s.Repositories[i] = repo
		}
		refreshed, refreshErr := refreshRepository(s, repo)
		if refreshErr != nil {
			refreshed.RefreshResult = "error"
			refreshed.RefreshReason = refreshErr.Error()
		}
		if installDependencies {
			if dependencyErr := refreshDependenciesAndInspect(&refreshed); dependencyErr != nil {
				dependencyFailures = append(dependencyFailures, fmt.Sprintf("%s: %v", refreshed.Name, dependencyErr))
			}
		} else {
			refreshed = inspectDependencies(refreshed)
		}
		s.Repositories[i] = refreshed
	}
	for i, reference := range s.References {
		s.References[i] = refreshReference(s, reference)
	}
	s.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if err := saveSession(s); err != nil {
		return s, err
	}
	if len(dependencyFailures) > 0 {
		return s, &DependencyRefreshError{Failures: dependencyFailures}
	}
	return s, nil
}

// StatusSession inspects current repository state without contacting remotes.
func StatusSession(ref string) (Session, error) {
	return statusSession(FindSession, ref)
}

// LookupStatusSession is StatusSession without recording agent presence.
func LookupStatusSession(ref string) (Session, error) {
	return statusSession(LookupSession, ref)
}

func statusSession(resolve func(string) (Session, error), ref string) (Session, error) {
	s, err := resolve(ref)
	if err != nil {
		return Session{}, err
	}
	release, err := acquireSessionLock(s.ID)
	if err != nil {
		return Session{}, err
	}
	defer release()
	s, err = loadSession(s.ID)
	if err != nil {
		return Session{}, err
	}
	inspectSessionWorktrees(&s)
	return s, nil
}

func inspectSessionWorktrees(s *Session) {
	nRepos := len(s.Repositories)
	total := nRepos + len(s.References)
	runBounded(total, func(i int) {
		if i < nRepos {
			s.Repositories[i] = inspectDependencies(inspectRepository(s.Repositories[i]))
			return
		}
		j := i - nRepos
		s.References[j] = inspectReference(s.References[j])
	})
}

func SetPolicy(ref string, freshness FreshnessPolicy, published PublishedPolicy) (Session, error) {
	s, err := FindSession(ref)
	if err != nil {
		return Session{}, err
	}
	release, err := acquireSessionLock(s.ID)
	if err != nil {
		return Session{}, err
	}
	defer release()
	s, err = loadSession(s.ID)
	if err != nil {
		return Session{}, err
	}
	if freshness == "" {
		freshness = s.Freshness
	}
	if published == "" {
		published = s.Published
	}
	if err := validatePolicies(freshness, published); err != nil {
		return Session{}, err
	}
	s.Freshness, s.Published = freshness, published
	s.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	return s, saveSession(s)
}

func defaultFreshness() FreshnessPolicy {
	if value := FreshnessPolicy(os.Getenv("XWING_FRESHNESS")); value != "" {
		return value
	}
	return FreshnessFetch
}

func defaultPublished() PublishedPolicy {
	if value := PublishedPolicy(os.Getenv("XWING_PUBLISHED")); value != "" {
		return value
	}
	return PublishedDeny
}

func validatePolicies(f FreshnessPolicy, p PublishedPolicy) error {
	switch f {
	case FreshnessOff, FreshnessFetch, FreshnessRebase, FreshnessStashRebase:
	default:
		return fmt.Errorf("freshness must be off, fetch, rebase, or stash-rebase; got %q", f)
	}
	switch p {
	case PublishedDeny, PublishedAllow:
	default:
		return fmt.Errorf("published must be deny or allow; got %q", p)
	}
	return nil
}

func newSessionID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate session id: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// generateSessionID is a test seam for proving that collisions are retried.
var generateSessionID = newSessionID

// uniqueSessionID avoids IDs that an existing name or ticket would prefix,
// because FindSession accepts ID prefixes.
func uniqueSessionID(sessions []Session) (string, error) {
	const maxAttempts = 128
	refs := make([]string, 0, len(sessions)*2)
	for _, session := range sessions {
		refs = append(refs, session.Name)
		if session.Ticket != "" {
			refs = append(refs, session.Ticket)
		}
	}
	for attempt := 0; attempt < maxAttempts; attempt++ {
		id, err := generateSessionID()
		if err != nil {
			return "", err
		}
		claimed := false
		for _, session := range sessions {
			if session.ID == id {
				claimed = true
				break
			}
		}
		if claimed {
			continue
		}
		for _, ref := range refs {
			if strings.HasPrefix(id, ref) {
				claimed = true
				break
			}
		}
		if !claimed {
			return id, nil
		}
	}
	return "", fmt.Errorf("generate session id: could not find an unclaimed resolver reference after %d attempts", maxAttempts)
}

// AssignSessionNumbers numbers pre-numbering manifests in memory, preserving
// every number already persisted.
func AssignSessionNumbers(sessions []Session) {
	used := map[int]bool{}
	for _, session := range sessions {
		if session.Number > 0 {
			used[session.Number] = true
		}
	}
	order := make([]int, len(sessions))
	for i := range sessions {
		order[i] = i
	}
	sort.Slice(order, func(i, j int) bool {
		a, b := sessions[order[i]], sessions[order[j]]
		if a.CreatedAt == b.CreatedAt {
			return a.ID < b.ID
		}
		return a.CreatedAt < b.CreatedAt
	})
	next := 1
	for _, index := range order {
		if sessions[index].Number > 0 {
			continue
		}
		for used[next] {
			next++
		}
		sessions[index].Number = next
		used[next] = true
		next++
	}
}

func nextSessionNumber(active []Session) (int, error) {
	sequencePath := filepath.Join(Home(), "environment-sequence")
	advanceFree := func(start int) (int, error) {
		next := start
		for {
			_, err := os.Lstat(filepath.Join(SessionsRoot(), strconv.Itoa(next)))
			if os.IsNotExist(err) {
				return next, nil
			}
			if err != nil {
				return 0, err
			}
			next++
		}
	}
	if data, err := os.ReadFile(sequencePath); err == nil {
		if stored, parseErr := strconv.Atoi(strings.TrimSpace(string(data))); parseErr == nil && stored > 0 {
			next, freeErr := advanceFree(stored + 1)
			if freeErr != nil {
				return 0, freeErr
			}
			if err := os.WriteFile(sequencePath, []byte(strconv.Itoa(next)+"\n"), 0o644); err != nil {
				return 0, err
			}
			return next, nil
		}
	} else if !os.IsNotExist(err) {
		return 0, err
	}
	all := append([]Session(nil), active...)
	archived, err := ListArchived()
	if err != nil {
		return 0, err
	}
	all = append(all, archived...)
	AssignSessionNumbers(all)
	last := 0
	for _, session := range all {
		if session.Number > last {
			last = session.Number
		}
	}
	next, err := advanceFree(last + 1)
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(Home(), 0o755); err != nil {
		return 0, err
	}
	if err := os.WriteFile(sequencePath, []byte(strconv.Itoa(next)+"\n"), 0o644); err != nil {
		return 0, err
	}
	return next, nil
}

func loadSessions() ([]Session, error) {
	sessions, unreadable, err := scanActiveSessions()
	if err == nil {
		err = firstManifestError(unreadable)
	}
	if err != nil {
		return nil, err
	}
	return sessions, nil
}

func scanEnvRoots() (active, archived []Session, unreadable []Unreadable, err error) {
	for _, root := range []string{SessionsRoot(), filepath.Join(Home(), "sessions")} {
		found, problems, scanErr := scanSessionDirs(root, loadSessionAt)
		if scanErr != nil {
			return nil, nil, nil, scanErr
		}
		for _, s := range found {
			if s.Status == "archived" {
				archived = append(archived, s)
			} else {
				active = append(active, s)
			}
		}
		for _, problem := range problems {
			// safety: an environment being created has no manifest yet.
			if !errors.Is(problem.err, fs.ErrNotExist) {
				unreadable = append(unreadable, problem)
			}
		}
	}
	sort.Slice(active, func(i, j int) bool {
		if active[i].Name == active[j].Name {
			return active[i].ID < active[j].ID
		}
		return active[i].Name < active[j].Name
	})
	AssignSessionNumbers(active)
	return active, archived, unreadable, nil
}

func scanActiveSessions() ([]Session, []Unreadable, error) {
	active, _, unreadable, err := scanEnvRoots()
	return active, unreadable, err
}

func loadSession(id string) (Session, error) {
	s, err := loadSessionRaw(id)
	if err != nil {
		return Session{}, err
	}
	if s.Number == 0 {
		s.Number = derivedSessionNumber(s.ID)
	}
	return s, nil
}

func loadSessionRaw(id string) (Session, error) {
	return loadSessionAt(SessionPath(id))
}

func loadSessionAt(root string) (Session, error) {
	path := filepath.Join(root, ".xwing")
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		data, err = os.ReadFile(filepath.Join(root, "environment.json"))
	}
	if err != nil {
		return Session{}, err
	}
	var s Session
	if err := yaml.Unmarshal(data, &s); err != nil {
		return Session{}, fmt.Errorf("read session %s: %w", root, err)
	}
	if s.Version == 1 {
		s.Version = sessionSchemaVersion
		if s.Ticket != "" && len(s.Tickets) == 0 {
			s.Tickets = []Annotation{{Value: s.Ticket, CreatedAt: s.CreatedAt}}
		}
	}
	if s.Version != sessionSchemaVersion {
		return Session{}, fmt.Errorf("session %s uses unsupported schema %d", s.ID, s.Version)
	}
	if s.Status == "" {
		s.Status = "ready"
	}
	defaultLastEntered(&s)
	defaultArchivedAt(&s)
	s.Path = root
	return s, nil
}

// defaultLastEntered treats an environment that was never entered as last used
// when it was created.
func defaultLastEntered(s *Session) {
	if s.LastEnteredAt == "" {
		s.LastEnteredAt = s.CreatedAt
	}
}

// defaultArchivedAt reads an archive written before archived_at was recorded
// as archived at its last update, which archiving itself stamps.
func defaultArchivedAt(s *Session) {
	if s.Status == "archived" && s.ArchivedAt == "" {
		s.ArchivedAt = s.UpdatedAt
	}
}

func derivedSessionNumber(id string) int {
	var sessions []Session
	for _, root := range []string{SessionsRoot(), filepath.Join(Home(), "sessions")} {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			path := filepath.Join(root, entry.Name(), ".xwing")
			data, err := os.ReadFile(path)
			if os.IsNotExist(err) {
				data, err = os.ReadFile(filepath.Join(root, entry.Name(), "environment.json"))
			}
			if err != nil {
				continue
			}
			var session Session
			if yaml.Unmarshal(data, &session) != nil || session.ID == "" {
				continue
			}
			sessions = append(sessions, session)
		}
	}
	AssignSessionNumbers(sessions)
	for _, session := range sessions {
		if session.ID == id {
			return session.Number
		}
	}
	return 0
}

func saveSession(s Session) error {
	if s.Repositories == nil {
		s.Repositories = []RepositoryState{}
	}
	dir, err := ensureSessionRoot(s)
	if err != nil {
		return err
	}
	return writeSessionManifest(s, dir)
}

func writeSessionManifest(s Session, dir string) error {
	s.Version = sessionSchemaVersion
	data, err := yaml.Marshal(s)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".xwing-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, filepath.Join(dir, ".xwing"))
}

func acquireSessionLock(id string) (func(), error) {
	return acquireLock("session-" + id)
}

func migrateLegacy() error {
	if _, err := os.Stat(WorktreesRoot()); os.IsNotExist(err) {
		return nil
	}
	release, err := acquireLock("sessions.index")
	if err != nil {
		return err
	}
	defer release()
	sessions, err := loadSessions()
	if err != nil {
		return err
	}
	legacy, err := scanLegacyEntries()
	if err != nil {
		return err
	}
	for _, entry := range legacy {
		idx := -1
		for i := range sessions {
			if sessions[i].Name == entry.Branch {
				if idx >= 0 {
					return fmt.Errorf("legacy session name %q is ambiguous", entry.Branch)
				}
				idx = i
			}
		}
		exceptID := ""
		if idx >= 0 {
			exceptID = sessions[idx].ID
		}
		if owner, kind := referenceOwner(sessions, entry.Branch, exceptID); owner != nil {
			return fmt.Errorf("legacy session name %q already identifies %s %q", entry.Branch, kind, owner.Name)
		}
		if idx < 0 {
			id, idErr := uniqueSessionID(sessions)
			if idErr != nil {
				return idErr
			}
			now := time.Now().UTC().Format(time.RFC3339)
			sessions = append(sessions, Session{
				Version: sessionSchemaVersion, ID: id, Name: entry.Branch,
				CreatedAt: now, UpdatedAt: now, LastEnteredAt: now, Freshness: safeDefaultFreshness(), Published: safeDefaultPublished(), Repositories: []RepositoryState{},
			})
			idx = len(sessions) - 1
		}
		releaseSession, lockErr := acquireSessionLock(sessions[idx].ID)
		if lockErr != nil {
			return lockErr
		}
		current, loadErr := loadSession(sessions[idx].ID)
		if loadErr != nil {
			if !os.IsNotExist(loadErr) {
				releaseSession()
				return loadErr
			}
			current = sessions[idx]
		}
		if sessionContainsPath([]Session{current}, entry.Path) {
			sessions[idx] = current
			releaseSession()
			continue
		}
		source, sourceErr := mainCheckout(entry.Path)
		if sourceErr != nil {
			source = entry.Path
		}
		state := StatePath(entry.Repo, entry.Branch)
		repo := inspectRepository(RepositoryState{
			Name: entry.Repo, Source: source, Path: entry.Path, State: state,
			Branch: entry.Branch, Base: defaultBranch(source), Legacy: true, RefreshResult: "migrated",
		})
		current.Repositories = append(current.Repositories, repo)
		sortRepositories(current.Repositories)
		current.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		if err := saveSession(current); err != nil {
			releaseSession()
			return err
		}
		sessions[idx] = current
		releaseSession()
	}
	return nil
}

func safeDefaultFreshness() FreshnessPolicy {
	value := defaultFreshness()
	if validatePolicies(value, PublishedDeny) != nil {
		return FreshnessFetch
	}
	return value
}

func safeDefaultPublished() PublishedPolicy {
	value := defaultPublished()
	if validatePolicies(FreshnessFetch, value) != nil {
		return PublishedDeny
	}
	return value
}

func scanLegacyEntries() ([]Entry, error) {
	root := WorktreesRoot()
	var entries []Entry
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) && path == root {
				return filepath.SkipDir
			}
			return err
		}
		if strings.HasPrefix(path, SessionsRoot()+string(filepath.Separator)) {
			return filepath.SkipDir
		}
		if d.IsDir() || d.Name() != ".git" {
			return nil
		}
		wt := filepath.Dir(path)
		rel, relErr := filepath.Rel(root, wt)
		if relErr != nil {
			return nil
		}
		repo, branch, ok := splitSlot(rel)
		if !ok {
			return nil
		}
		if current := currentBranch(wt); current != "" {
			branch = current
		}
		entries = append(entries, Entry{Path: wt, Repo: repo, Branch: branch, Head: shortHead(wt)})
		return filepath.SkipDir
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	return entries, nil
}

func sessionContainsPath(sessions []Session, path string) bool {
	for _, s := range sessions {
		for _, repo := range sessionWorktrees(s) {
			if samePath(repo.Path, path) {
				return true
			}
		}
	}
	return false
}

func resultFromRepository(s Session, repo RepositoryState, created bool, wired []string, includeMissingWarnings bool) Result {
	return Result{
		Path: repo.Path, Repo: repo.Name, Branch: repo.Branch, Created: created, Wired: wired, State: repo.State,
		SessionID: s.ID, SessionName: s.Name, Ticket: s.Ticket, Freshness: string(s.Freshness), Stale: repo.Stale,
		BaseRevision: repo.BaseRevision, RefreshResult: repo.RefreshResult, RefreshReason: repo.RefreshReason,
		Dependencies:       append([]DependencyState(nil), repo.Dependencies...),
		DependencyWarnings: dependencyWarnings(repo.Dependencies, includeMissingWarnings),
	}
}

func sortRepositories(repos []RepositoryState) {
	sort.Slice(repos, func(i, j int) bool {
		if repos[i].Name == repos[j].Name {
			return repos[i].Path < repos[j].Path
		}
		return repos[i].Name < repos[j].Name
	})
}

func repositorySlotName(s Session, name, source string) string {
	for _, repo := range sessionWorktrees(s) {
		if repo.Name == name && !samePath(repo.Source, source) {
			sum := sha256.Sum256([]byte(canonicalPath(source)))
			return fmt.Sprintf("%s-%x", name, sum[:4])
		}
	}
	return name
}

func samePath(a, b string) bool {
	return canonicalPath(a) == canonicalPath(b)
}

func pathInside(path, root string) bool {
	rel, err := filepath.Rel(canonicalPath(root), canonicalPath(path))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func canonicalPath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	return filepath.Clean(abs)
}

// forgetRepository drops path from every manifest that records it. heldID
// names a session whose lock the caller already holds.
func forgetRepository(path, heldID string) error {
	sessions, err := loadSessions()
	if err != nil {
		return fmt.Errorf("load sessions: %w", err)
	}
	for _, snapshot := range sessions {
		if recordedIn(snapshot, path).Path == "" {
			continue
		}
		if snapshot.ID == heldID {
			err = forgetRepositoryLocked(snapshot.ID, path)
		} else {
			err = forgetRepositoryFromSession(snapshot.ID, path)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func forgetRepositoryFromSession(id, path string) error {
	release, err := acquireSessionLock(id)
	if err != nil {
		return fmt.Errorf("lock session %s: %w", id, err)
	}
	defer release()
	return forgetRepositoryLocked(id, path)
}

func forgetRepositoryLocked(id, path string) error {
	s, err := loadSession(id)
	if err != nil {
		return fmt.Errorf("load session %s: %w", id, err)
	}
	before := len(s.References)
	refs := s.References[:0]
	for _, repo := range s.References {
		if !samePath(repo.Path, path) {
			refs = append(refs, repo)
		}
	}
	s.References = refs
	kept := s.Repositories[:0]
	for _, repo := range s.Repositories {
		if !samePath(repo.Path, path) {
			kept = append(kept, repo)
		}
	}
	if len(kept) == len(s.Repositories) && before == len(s.References) {
		return nil
	}
	s.Repositories = kept
	s.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if err := saveSession(s); err != nil {
		return fmt.Errorf("save session %s: %w", id, err)
	}
	return nil
}
