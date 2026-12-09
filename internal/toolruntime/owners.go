package toolruntime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/wingstack-dev/xwing/internal/processowner"
)

type activeOwner struct {
	Role      string                 `json:"role"`
	Reference processowner.Reference `json:"reference"`
}

func ownerRoot(s Spec) string   { return filepath.Join(s.RuntimeRoot, "owners") }
func ownerPrefix(s Spec) string { return "candidate/" + s.SessionID + "/" + s.Tool + "/" }
func ownerScope(s Spec) string {
	sum := sha256.Sum256([]byte(s.Binary))
	return ownerPrefix(s) + hex.EncodeToString(sum[:])
}

func ownerOptions(s Spec, ref processowner.Reference) processowner.Options {
	scope := ref.Scope
	if scope == "" {
		scope = ownerScope(s)
	}
	return processowner.Options{Root: ownerRoot(s), Scope: scope, Grace: 5 * time.Second, Force: 5 * time.Second}
}

func activeOwnerPath(s Spec, ref processowner.Reference) string {
	return filepath.Join(s.RuntimeRoot, "active-owners", filepath.Base(ref.Path))
}

func validOwnerReference(s Spec, ref processowner.Reference) error {
	if filepath.Dir(ref.Path) != ownerRoot(s) || !strings.HasPrefix(ref.Scope, ownerPrefix(s)) {
		return errors.New("protected owner does not belong to this candidate runtime")
	}
	digest := strings.TrimPrefix(ref.Scope, ownerPrefix(s))
	decoded, err := hex.DecodeString(digest)
	if err != nil || len(decoded) != 32 {
		return errors.New("protected owner scope is malformed")
	}
	return nil
}

func registerOwner(s Spec, role string, ref processowner.Reference) error {
	if err := validOwnerReference(s, ref); err != nil {
		return err
	}
	path := activeOwnerPath(s, ref)
	if err := noSymlink(filepath.Dir(path)); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(activeOwner{role, ref})
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Close())
}

func forgetOwner(s Spec, ref processowner.Reference) error {
	path := activeOwnerPath(s, ref)
	var entry activeOwner
	present, err := readRuntimeJSON(path, &entry, 4096)
	if err != nil || !present {
		return err
	}
	if entry.Reference != ref {
		return errors.New("protected owner registration changed during cleanup")
	}
	return os.Remove(path)
}

func readActiveOwners(s Spec) ([]activeOwner, error) {
	dir := filepath.Join(s.RuntimeRoot, "active-owners")
	if err := noSymlink(dir); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(entries) > 256 {
		return nil, errors.New("too many retained protected owners; inspect runtime before continuing")
	}
	result := make([]activeOwner, 0, len(entries))
	for _, entry := range entries {
		var owner activeOwner
		present, err := readRuntimeJSON(filepath.Join(dir, entry.Name()), &owner, 4096)
		if err != nil {
			return nil, err
		}
		if !present {
			continue
		}
		switch owner.Role {
		case "foreground", "daemon", "service-daemon", "service-dashboard":
		default:
			return nil, errors.New("unknown protected owner role")
		}
		if err = validOwnerReference(s, owner.Reference); err != nil {
			return nil, err
		}
		if entry.Name() != filepath.Base(owner.Reference.Path) {
			return nil, errors.New("protected owner registration name changed")
		}
		result = append(result, owner)
	}
	return result, nil
}

func inspectReference(s Spec, ref processowner.Reference) (processowner.Status, error) {
	if err := validOwnerReference(s, ref); err != nil {
		return processowner.Status{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	status, err := processowner.Inspect(ctx, ownerOptions(s, ref), ref)
	if err != nil {
		var incomplete *processowner.IncompleteError
		if !errors.As(err, &incomplete) {
			err = &processowner.IncompleteError{RecordPath: ref.Path, Reason: err.Error()}
		}
	}
	return status, err
}

func settleOwner(s Spec, ref processowner.Reference, launchErr error) error {
	if ref.Path == "" {
		return nil
	}
	var notStarted *processowner.NotStartedError
	var exited *processowner.ExitError
	if launchErr == nil || errors.As(launchErr, &exited) || errors.As(launchErr, &notStarted) {
		return forgetOwner(s, ref)
	}
	status, err := inspectReference(s, ref)
	if err != nil {
		return err
	}
	if !status.Complete {
		return &processowner.IncompleteError{RecordPath: ref.Path, Reason: "owner has not acknowledged descendant cleanup"}
	}
	return forgetOwner(s, ref)
}

func checkActiveOwners(s Spec, stop bool) error {
	entries, err := readActiveOwners(s)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		status, err := inspectReference(s, entry.Reference)
		if err != nil && stop {
			ctx, cancel := context.WithTimeout(context.Background(), 13*time.Second)
			err = processowner.Stop(ctx, ownerOptions(s, entry.Reference), entry.Reference)
			cancel()
			if err == nil {
				status, err = inspectReference(s, entry.Reference)
			}
		}
		if err != nil {
			return err
		}
		if status.Complete {
			if err = forgetOwner(s, entry.Reference); err != nil {
				return err
			}
			continue
		}
		if !stop {
			if strings.HasPrefix(entry.Role, "service-") && status.PayloadAlive && status.Error == "" {
				receipt, e := readDashboard(s)
				if e == nil && receipt.Daemon.Owner == entry.Reference {
					continue
				}
			}
			return &processowner.IncompleteError{RecordPath: entry.Reference.Path, Reason: "prior protected execution remains active or unverified"}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 13*time.Second)
		err = processowner.Stop(ctx, ownerOptions(s, entry.Reference), entry.Reference)
		cancel()
		if err != nil {
			return err
		}
		if err = forgetOwner(s, entry.Reference); err != nil {
			return err
		}
	}
	return nil
}

func runForeground(ctx context.Context, s Spec, cmd *exec.Cmd) error {
	var ref processowner.Reference
	opts := ownerOptions(s, ref)
	opts.Register = func(r processowner.Reference) error { ref = r; return registerOwner(s, "foreground", r) }
	err := processowner.Run(ctx, cmd, opts)
	return errors.Join(settleOwner(s, ref, err), err)
}

func startManaged(ctx context.Context, s Spec, cmd *exec.Cmd, role string) (*processowner.Process, processInfo, error) {
	var ref processowner.Reference
	opts := ownerOptions(s, ref)
	opts.Register = func(r processowner.Reference) error { ref = r; return registerOwner(s, role, r) }
	p, err := processowner.Start(ctx, cmd, opts)
	if err != nil {
		return nil, processInfo{}, errors.Join(err, settleOwner(s, ref, err))
	}
	info := processInfo{PID: p.Identity.PID, Birth: p.Identity.Birth, Binary: s.Binary, Owner: p.Reference, controller: p}
	return p, info, nil
}

func startOwned(ctx context.Context, s Spec, cmd *exec.Cmd) (func() error, chan error, processInfo, error) {
	p, info, err := startManaged(ctx, s, cmd, "daemon")
	if err != nil {
		return nil, nil, info, err
	}
	watching, cancelWatching := context.WithCancel(context.WithoutCancel(ctx))
	done := make(chan error, 1)
	finished := make(chan struct{})
	go func() {
		err := p.Wait(watching)
		p.Close()
		cancelWatching()
		close(finished)
		done <- err
	}()
	stop := func() error {
		defer func() {
			cancelWatching()
			<-finished
		}()
		stopping, cancel := context.WithTimeout(context.Background(), 13*time.Second)
		defer cancel()
		err := processowner.Stop(stopping, ownerOptions(s, p.Reference), p.Reference)
		if err != nil {
			return err
		}
		return forgetOwner(s, p.Reference)
	}
	return stop, done, info, nil
}

func infoOwnerStatus(info processInfo) (processowner.Status, error) {
	if info.Owner.Path == "" {
		return processowner.Status{}, errors.New("candidate lacks a protected owner reference")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return processowner.Inspect(ctx, processowner.Options{Root: filepath.Dir(info.Owner.Path), Scope: info.Owner.Scope}, info.Owner)
}

func ownedServiceAlive(info processInfo) (bool, error) {
	if info.PID <= 0 {
		if info.PID < 0 || info.Birth != "" || info.Binary != "" || info.Owner.Path != "" || info.Owner.Scope != "" {
			return false, errors.New("zero-pid service cannot carry protected ownership")
		}
		return false, nil
	}
	if info.Owner.Path == "" {
		return legacyServiceAlive(info)
	}
	status, err := infoOwnerStatus(info)
	if err != nil {
		return false, err
	}
	if status.PID != info.PID || status.Birth != info.Birth || status.Binary != info.Binary {
		return false, errors.New("candidate payload identity differs from protected owner")
	}
	if status.Complete {
		return false, nil
	}
	if !status.PayloadAlive {
		return false, &processowner.IncompleteError{RecordPath: info.Owner.Path, Reason: "payload exited but descendants remain unverified"}
	}
	return true, nil
}

func stopOwnedService(info processInfo) error {
	if info.PID <= 0 {
		if info.PID < 0 || info.Birth != "" || info.Binary != "" || info.Owner.Path != "" || info.Owner.Scope != "" {
			return errors.New("zero-pid service cannot authorize protected cleanup")
		}
		return nil
	}
	if info.Owner.Path == "" {
		return legacyGroupAbsent(info.PID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 13*time.Second)
	defer cancel()
	return processowner.Stop(ctx, processowner.Options{Root: filepath.Dir(info.Owner.Path), Scope: info.Owner.Scope}, info.Owner)
}

func detachService(ctx context.Context, info *processInfo) error {
	if info.controller == nil {
		return errors.New("new service has no provisional controller")
	}
	p := info.controller
	err := p.Detach(ctx)
	p.Close()
	info.controller = nil
	return err
}

func validateProcessOwner(s Spec, info processInfo) error {
	if info.PID <= 0 {
		if info.PID < 0 || info.Birth != "" || info.Binary != "" || info.Owner.Path != "" || info.Owner.Scope != "" {
			return errors.New("zero-pid service cannot carry protected ownership")
		}
		return nil
	}
	if info.Owner.Path == "" {
		return fmt.Errorf("candidate service %d has legacy ownership; refresh its manager", info.PID)
	}
	if err := validOwnerReference(s, info.Owner); err != nil {
		return err
	}
	if info.Owner.Scope != ownerScope(s) {
		return errors.New("candidate owner belongs to another artifact generation")
	}
	return nil
}

func retireLegacy(s Spec) error {
	entries, err := readActiveOwners(s)
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return errors.New("legacy runtime has protected ownership records; inspect with its current manager")
	}
	if err = legacyInactive(s); err != nil {
		return err
	}
	paths := []string{dashboardPath(s), filepath.Join(s.RuntimeRoot, "daemon.json")}
	if s.Tool == "sparkwing" {
		paths = append(paths, filepath.Join(s.RuntimeRoot, "home", ".sparkwing", "dashboard.pid"))
	}
	for _, path := range paths {
		if err = noSymlink(path); err != nil {
			return err
		}
		if err = os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func validateStoredOwnerIdentities(s Spec) error {
	receipt, err := readDashboard(s)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var infos []processInfo
	if err == nil {
		infos = append(infos, receipt.Daemon)
	}
	var daemon processInfo
	if present, e := readRuntimeJSON(filepath.Join(s.RuntimeRoot, "daemon.json"), &daemon, 4096); e != nil {
		return e
	} else if present {
		infos = append(infos, daemon)
	}
	for _, info := range infos {
		if err := validateProcessOwner(s, info); err != nil {
			return err
		}
		if info.PID == 0 {
			continue
		}
		status, err := inspectReference(s, info.Owner)
		if err != nil {
			return err
		}
		if status.PID != info.PID || status.Birth != info.Birth || status.Binary != info.Binary {
			return errors.New("stored service identity differs from its protected owner; no process was changed")
		}
	}
	return nil
}

func removeCompletedDaemonRecord(s Spec) error {
	path := filepath.Join(s.RuntimeRoot, "daemon.json")
	var info processInfo
	present, err := readRuntimeJSON(path, &info, 4096)
	if err != nil || !present {
		return err
	}
	if err = validateProcessOwner(s, info); err != nil {
		return err
	}
	status, err := inspectReference(s, info.Owner)
	if err != nil {
		return err
	}
	if !status.Complete {
		return &processowner.IncompleteError{RecordPath: info.Owner.Path, Reason: "daemon cleanup is incomplete"}
	}
	return os.Remove(path)
}

func inspectOwnerActivity(s Spec) (string, string) {
	entries, err := readActiveOwners(s)
	if err != nil {
		return "unverified", err.Error()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	activity := ""
	for i, entry := range entries {
		if i >= 16 {
			return "unverified", "additional owner inspections omitted; inspect active-owners in the private runtime"
		}
		status, err := processowner.Inspect(ctx, ownerOptions(s, entry.Reference), entry.Reference)
		if err != nil {
			return "unverified", fmt.Sprintf("protected owner unavailable: %s", entry.Reference.Path)
		}
		if status.Complete {
			continue
		}
		if status.Error != "" || !status.PayloadAlive {
			return "unverified", fmt.Sprintf("protected cleanup incomplete: %s", entry.Reference.Path)
		}
		if strings.HasPrefix(entry.Role, "service-") {
			if activity == "" {
				activity = "service"
			}
		} else {
			activity = "active"
		}
	}
	return activity, ""
}
