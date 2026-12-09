//go:build linux

package processowner

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

type peerKey struct{}

func connectionContext(ctx context.Context, connection net.Conn) context.Context {
	pid, uid, err := peerIDs(connection)
	if err != nil || uid != os.Geteuid() {
		return ctx
	}
	return context.WithValue(ctx, peerKey{}, pid)
}

func peerIDs(connection net.Conn) (int, int, error) {
	socket, ok := connection.(*net.UnixConn)
	if !ok {
		return 0, 0, errors.New("owner control must use Unix sockets")
	}
	raw, err := socket.SyscallConn()
	if err != nil {
		return 0, 0, err
	}
	var credential *unix.Ucred
	var readErr error
	if err = raw.Control(func(fd uintptr) {
		credential, readErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return 0, 0, err
	}
	if readErr != nil {
		return 0, 0, readErr
	}
	return int(credential.Pid), int(credential.Uid), nil
}

func (s *ownerState) register(r *http.Request, req request) response {
	peer, ok := r.Context().Value(peerKey{}).(int)
	if !ok {
		return response{Error: "registration peer is unverified"}
	}
	if len(req.ChildID) != 32 || len(req.ChildHash) != 64 || !filepath.IsAbs(req.Child.Path) || filepath.Clean(req.Child.Path) != req.Child.Path || filepath.Base(req.Child.Path) != req.ChildID+".json" || req.Child.Scope == "" {
		return response{Error: "invalid child owner registration"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.record.Status.Phase != "running" {
		return response{Error: "enclosing owner is draining"}
	}
	if err := verifiedAncestor(peer, s.record.Status.OwnerPID, s.record.OwnerBirth); err != nil {
		return response{Error: "registration caller is not inside the candidate's protected owner. A separately supervised process, such as a local CI runner, can start commands outside that process tree. Run this command with the installed or published tool outside the candidate wrapper"}
	}
	binding := registration{ParentID: s.record.ID, ParentPID: s.record.Status.OwnerPID, ParentBirth: s.record.OwnerBirth, Boot: s.record.Boot, ChildID: req.ChildID, ChildHash: req.ChildHash, Child: req.Child}
	path := filepath.Join(filepath.Dir(s.launch.RecordPath), s.record.ID+"-"+req.ChildID+".bind")
	data, err := json.Marshal(binding)
	if err != nil {
		return response{Error: "cannot encode child owner registration"}
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return response{Error: "cannot reserve child owner registration"}
	}
	_, err = file.Write(data)
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		return response{Error: "cannot persist child owner registration"}
	}
	return response{Certificate: path, Status: s.record.Status}
}

func verifiedAncestor(peer, owner int, birth string) error {
	if err := verifyProcView(); err != nil {
		return err
	}
	current, err := snapshot(peer)
	if err != nil {
		return err
	}
	handle, err := unix.PidfdOpen(peer, 0)
	if err != nil {
		return err
	}
	defer func() { cleanupError("close ancestry handle", unix.Close(handle)) }()
	seen := map[int]bool{}
	for depth := 0; depth < 64; depth++ {
		if current.PID == owner && current.Birth == birth {
			return nil
		}
		if current.Parent <= 1 || seen[current.PID] {
			return errors.New("enclosing owner is not an ancestor")
		}
		seen[current.PID] = true
		parentHandle, err := unix.PidfdOpen(current.Parent, 0)
		if err != nil {
			return err
		}
		parent, err := snapshot(current.Parent)
		after, afterErr := snapshot(current.PID)
		if err != nil || afterErr != nil || after.Birth != current.Birth || after.Parent != current.Parent {
			cleanupError("close changed ancestry handle", unix.Close(parentHandle))
			return errors.New("process ancestry changed during registration")
		}
		cleanupError("close ancestry child handle", unix.Close(handle))
		handle = parentHandle
		current = parent
	}
	return errors.New("owner ancestry exceeds its inspection bound")
}

func validateParentAtCreation(cfg launch) error {
	if cfg.Record.Parent == nil {
		return nil
	}
	parent, err := registeredParent(Reference{Path: cfg.RecordPath, Scope: cfg.Record.Scope}, cfg.Record)
	if err != nil {
		return err
	}
	if parent.Status.Complete {
		return errors.New("enclosing owner completed before child creation")
	}
	if err = verifyOwner(parent); err != nil {
		return err
	}
	return verifiedAncestor(os.Getpid(), parent.Status.OwnerPID, parent.OwnerBirth)
}
