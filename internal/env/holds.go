package env

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Hold records that work outside Xwing, such as an agent thread or a schedule,
// still needs an environment. An owner names the application instance that
// placed it and a key names the work within that owner, so independent users
// hold and release the same environment without affecting each other.
//
// A hold blocks automatic archiving and deletion and every explicit archive,
// close, delete and removal of the environment. Holds never expire: the owner
// releases one when its work ends, and a user releases a stale one by hand.
type Hold struct {
	SessionID string `json:"session_id"`
	Owner     string `json:"owner"`
	Key       string `json:"key"`
	Label     string `json:"label"`
	Detail    string `json:"detail,omitempty"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// Hold registration results.
const (
	HoldCreated   = "created"
	HoldUpdated   = "updated"
	HoldUnchanged = "unchanged"
	HoldReleased  = "released"
	HoldAbsent    = "absent"
)

const (
	holdFileVersion = 1
	maxHoldLabel    = 200
	maxHoldDetail   = 2000
)

var holdIdentifier = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@/+=-]{0,127}$`)

type holdFile struct {
	Version int    `json:"version"`
	Holds   []Hold `json:"holds"`
}

// HoldsRoot holds one file per held environment, keyed by immutable ID, so a
// hold survives archive and restore without moving.
func HoldsRoot() string { return filepath.Join(Home(), "holds") }

func holdsPath(id string) (string, error) {
	if id == "" || id == "." || id == ".." || filepath.Base(id) != id {
		return "", fmt.Errorf("invalid environment identity %q", id)
	}
	return filepath.Join(HoldsRoot(), id+".json"), nil
}

// ValidateHoldIdentity checks an owner and key: 1-128 characters of letters,
// digits and . _ : @ / + = -, starting with a letter or digit.
func ValidateHoldIdentity(owner, key string) error {
	if !holdIdentifier.MatchString(owner) {
		return fmt.Errorf("hold owner %q must be 1-128 characters of letters, digits and . _ : @ / + = -, starting with a letter or digit", owner)
	}
	if !holdIdentifier.MatchString(key) {
		return fmt.Errorf("hold key %q must be 1-128 characters of letters, digits and . _ : @ / + = -, starting with a letter or digit", key)
	}
	return nil
}

func validateHoldText(field, value string, required bool, limit int) error {
	if required && strings.TrimSpace(value) == "" {
		return fmt.Errorf("hold %s is required", field)
	}
	if !utf8.ValidString(value) || utf8.RuneCountInString(value) > limit {
		return fmt.Errorf("hold %s must be valid UTF-8 of at most %d characters", field, limit)
	}
	if strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return fmt.Errorf("hold %s must be one line without control characters", field)
	}
	return nil
}

// ReadHolds returns an environment's holds, oldest first. An environment
// without holds returns none.
func ReadHolds(id string) ([]Hold, error) {
	path, err := holdsPath(id)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var file holdFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("read holds %s: %w", path, err)
	}
	if file.Version != holdFileVersion {
		return nil, fmt.Errorf("read holds %s: unsupported version %d", path, file.Version)
	}
	for i := range file.Holds {
		file.Holds[i].SessionID = id
	}
	return file.Holds, nil
}

// ListHolds returns every recorded hold, including holds on environments that
// no longer exist, ordered by environment, owner and key.
func ListHolds() ([]Hold, error) {
	entries, err := os.ReadDir(HoldsRoot())
	if os.IsNotExist(err) {
		return []Hold{}, nil
	}
	if err != nil {
		return nil, err
	}
	holds := []Hold{}
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".json")
		if !ok || !entry.Type().IsRegular() {
			continue
		}
		found, err := ReadHolds(id)
		if err != nil {
			return nil, err
		}
		holds = append(holds, found...)
	}
	sort.Slice(holds, func(i, j int) bool {
		a, b := holds[i], holds[j]
		if a.SessionID != b.SessionID {
			return a.SessionID < b.SessionID
		}
		if a.Owner != b.Owner {
			return a.Owner < b.Owner
		}
		return a.Key < b.Key
	})
	return holds, nil
}

func writeHolds(id string, holds []Hold) error {
	path, err := holdsPath(id)
	if err != nil {
		return err
	}
	if len(holds) == 0 {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(HoldsRoot(), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(holdFile{Version: holdFileVersion, Holds: holds}, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(HoldsRoot(), ".holds-")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, writeErr := tmp.Write(append(data, '\n'))
	if err := errors.Join(writeErr, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// RegisterHold records or updates the hold an owner and key place on an active
// or archived environment. Registering the same owner, key, label and detail
// again changes nothing.
func RegisterHold(ref, owner, key, label, detail string) (Hold, string, error) {
	if err := ValidateHoldIdentity(owner, key); err != nil {
		return Hold{}, "", err
	}
	label = strings.TrimSpace(label)
	detail = strings.TrimSpace(detail)
	if err := validateHoldText("label", label, true, maxHoldLabel); err != nil {
		return Hold{}, "", err
	}
	if err := validateHoldText("detail", detail, false, maxHoldDetail); err != nil {
		return Hold{}, "", err
	}
	s, err := InspectDeleteSession(ref)
	if err != nil {
		return Hold{}, "", err
	}
	release, err := acquireSessionLock(s.ID)
	if err != nil {
		return Hold{}, "", err
	}
	defer release()
	// safety: the environment may have been deleted while this waited for its lock.
	if _, err := InspectDeleteSession("id:" + s.ID); err != nil {
		return Hold{}, "", err
	}
	holds, err := ReadHolds(s.ID)
	if err != nil {
		return Hold{}, "", err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	for i, h := range holds {
		if h.Owner != owner || h.Key != key {
			continue
		}
		if h.Label == label && h.Detail == detail {
			return h, HoldUnchanged, nil
		}
		holds[i].Label, holds[i].Detail, holds[i].UpdatedAt = label, detail, now
		if err := writeHolds(s.ID, holds); err != nil {
			return Hold{}, "", err
		}
		return holds[i], HoldUpdated, nil
	}
	h := Hold{SessionID: s.ID, Owner: owner, Key: key, Label: label, Detail: detail, CreatedAt: now, UpdatedAt: now}
	if err := writeHolds(s.ID, append(holds, h)); err != nil {
		return Hold{}, "", err
	}
	recordHoldActivity(s.ID, "environment.hold.registered", h)
	return h, HoldCreated, nil
}

// ReleaseHold removes one owner and key's hold. Releasing a hold that does not
// exist succeeds with HoldAbsent. An id:<immutable-id> reference releases holds
// left on an environment that no longer exists.
func ReleaseHold(ref, owner, key string) (Hold, string, error) {
	if err := ValidateHoldIdentity(owner, key); err != nil {
		return Hold{}, "", err
	}
	id, err := holdSessionID(ref)
	if err != nil {
		return Hold{}, "", err
	}
	release, err := acquireSessionLock(id)
	if err != nil {
		return Hold{}, "", err
	}
	defer release()
	holds, err := ReadHolds(id)
	if err != nil {
		return Hold{}, "", err
	}
	for i, h := range holds {
		if h.Owner == owner && h.Key == key {
			// safety: a hold can outlive its environment, whose log must not be recreated, and a
			// release whose activity cannot be logged keeps the hold rather than lose the grace.
			recorded, err := environmentRecorded(id)
			if err != nil {
				return Hold{}, "", err
			}
			if err := writeHolds(id, append(holds[:i:i], holds[i+1:]...)); err != nil {
				return Hold{}, "", err
			}
			if recorded {
				recordHoldActivity(id, "environment.hold.released", h)
			}
			return h, HoldReleased, nil
		}
	}
	return Hold{SessionID: id, Owner: owner, Key: key}, HoldAbsent, nil
}

// environmentRecorded reports whether an active or archived environment with id
// still has a manifest, reading only that environment's own paths.
func environmentRecorded(id string) (bool, error) {
	_, err := os.Lstat(manifestPath(id))
	if err == nil {
		return true, nil
	}
	if !os.IsNotExist(err) {
		return false, fmt.Errorf("inspect environment %s: %w", id, err)
	}
	return false, nil
}

// recordHoldActivity logs a hold change as environment activity, so automatic
// archiving waits a full maintenance.archive_after_days after the work that
// held the environment lets it go. A lost event only shortens that wait.
func recordHoldActivity(id, eventType string, h Hold) {
	_, _ = RecordEvent(id, eventType, "", map[string]string{"owner": h.Owner, "key": h.Key})
}

func holdSessionID(ref string) (string, error) {
	s, err := InspectDeleteSession(ref)
	if err == nil {
		return s.ID, nil
	}
	id, exact := strings.CutPrefix(strings.TrimSpace(ref), "id:")
	if !exact {
		return "", err
	}
	if _, pathErr := holdsPath(id); pathErr != nil {
		return "", pathErr
	}
	return id, nil
}

// holdBlockers describes each hold on an environment with the command that
// releases it. An unreadable hold file blocks too.
func holdBlockers(id string) ([]Hold, []string) {
	holds, err := ReadHolds(id)
	if err != nil {
		return nil, []string{"inspect external holds: " + err.Error()}
	}
	blockers := make([]string, 0, len(holds))
	for _, h := range holds {
		blockers = append(blockers, fmt.Sprintf("held by %s %s (%q); release with xwing env hold release --session id:%s --owner %s --key %s", h.Owner, h.Key, h.Label, id, h.Owner, h.Key))
	}
	return holds, blockers
}

// GuardHolds refuses to retire an environment that external work holds.
func GuardHolds(id string) error {
	if _, blockers := holdBlockers(id); len(blockers) > 0 {
		return fmt.Errorf("environment is in use by external work: %s", strings.Join(blockers, "; "))
	}
	return nil
}

// Retirement holds an environment's lock from its hold check until archive or
// deletion finishes. Registration takes the same lock, so a hold either exists
// first and refuses retirement before anything changes, or waits and sees the
// result. Callers stop apps, retire candidate tools and run hooks while it is
// open, then call Archive or Delete and always Release.
type Retirement struct {
	Session Session
	release func()
}

// BeginRetirement locks an active or archived environment and refuses it when
// external work holds it.
func BeginRetirement(id string) (*Retirement, error) {
	release, err := acquireSessionLock(id)
	if err != nil {
		return nil, err
	}
	s, err := loadSession(id)
	if os.IsNotExist(err) {
		s, err = InspectDeleteSession("id:" + id)
	}
	if err == nil {
		err = GuardHolds(id)
	}
	if err != nil {
		release()
		return nil, err
	}
	return &Retirement{Session: s, release: release}, nil
}

// Release unlocks the environment. It is safe to call more than once.
func (r *Retirement) Release() {
	if r.release != nil {
		r.release()
		r.release = nil
	}
}

// Archive archives the active environment.
func (r *Retirement) Archive() (Session, error) {
	if r.Session.Status == "archived" {
		return Session{}, fmt.Errorf("environment #%03d is already archived", r.Session.Number)
	}
	return archiveSessionLocked(r.Session)
}

// AutoArchive archives the environment when its automatic archive is due.
func (r *Retirement) AutoArchive(now time.Time) (Session, error) {
	if l := ScheduleLifecycle(r.Session, now); l.Action != LifecycleArchive || !l.Eligible() {
		return Session{}, fmt.Errorf("environment is not due for automatic archiving (last activity %s)", l.Since)
	}
	return r.Archive()
}

// Delete applies the deletion rules and permanently removes the environment.
func (r *Retirement) Delete(confirmID string, discardWork bool) (DeleteReport, error) {
	return deleteSessionLocked(r.Session.ID, confirmID, discardScope(discardWork))
}

// CheckAutoDelete reports why the archive may not be deleted automatically at
// now: it is no longer due, a lifecycle guard blocks it, or its worktrees whose
// repository is gone differ from approved, the ones a caller reported. A
// caller checks it under the retirement lock before stopping anything.
func (r *Retirement) CheckAutoDelete(now time.Time, approved []OrphanedWorktree) error {
	l := assessLifecycle(r.Session, now, len(approved) > 0)
	if l.Action != LifecycleDelete || !l.Eligible() {
		return fmt.Errorf("environment is no longer eligible for automatic deletion: %s", strings.Join(l.Blockers, "; "))
	}
	if !slices.Equal(l.Orphaned, approved) {
		return fmt.Errorf("its worktrees whose repository is gone changed since they were reported; run gc again")
	}
	return nil
}

// AutoDelete deletes the archive once CheckAutoDelete passes, discarding only
// the approved orphaned worktrees, each only while its loss is unchanged.
func (r *Retirement) AutoDelete(now time.Time, approved []OrphanedWorktree) (DeleteReport, error) {
	if err := r.CheckAutoDelete(now, approved); err != nil {
		return DeleteReport{}, err
	}
	return deleteSessionLocked(r.Session.ID, r.Session.ID, approvedOrphans(approved))
}

// CheckStorageDelete reports why storage pressure may not delete the archive at
// now. It reads the session loaded under the retirement lock, so an archive
// restored or rearchived since it was selected is judged by its current age;
// a caller checks it before stopping anything.
func (r *Retirement) CheckStorageDelete(now time.Time, protect time.Duration) error {
	if l := AssessStorageDelete(r.Session, now, protect); !l.Eligible() {
		return fmt.Errorf("environment is not eligible for deletion: %s", strings.Join(l.Blockers, "; "))
	}
	return nil
}

// StorageDelete deletes the archive once CheckStorageDelete passes.
func (r *Retirement) StorageDelete(now time.Time, protect time.Duration) (DeleteReport, error) {
	if err := r.CheckStorageDelete(now, protect); err != nil {
		return DeleteReport{}, err
	}
	return deleteSessionLocked(r.Session.ID, r.Session.ID, discardScope(false))
}
