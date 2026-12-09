package toolruntime

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const (
	leaseEnv     = "XWING_CANDIDATE_LEASE"
	leaseRootEnv = "XWING_CANDIDATE_RUNTIME"
)

type invocationLease struct {
	Token  string `json:"token"`
	Binary string `json:"binary"`
	PID    int    `json:"pid"`
	Birth  string `json:"birth"`
}

func writeLease(s Spec) (invocationLease, func(), error) {
	var random [24]byte
	if _, err := rand.Read(random[:]); err != nil {
		return invocationLease{}, nil, err
	}
	birth, err := processBirth(os.Getpid())
	if err != nil {
		return invocationLease{}, nil, err
	}
	lease := invocationLease{Token: hex.EncodeToString(random[:]), Binary: s.Binary, PID: os.Getpid(), Birth: birth}
	data, err := json.Marshal(lease)
	if err != nil {
		return lease, nil, err
	}
	path := filepath.Join(s.RuntimeRoot, "invocation.json")
	if err := noSymlink(path); err != nil {
		return lease, nil, err
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return lease, nil, err
	}
	return lease, func() { _ = os.Remove(path) }, nil
}

func inheritedLease(s Spec) (invocationLease, bool, error) {
	token, root := os.Getenv(leaseEnv), os.Getenv(leaseRootEnv)
	if token == "" && root == "" {
		return invocationLease{}, false, nil
	}
	fail := func() (invocationLease, bool, error) {
		return invocationLease{}, false, errors.New("candidate invocation lease is stale or does not match this runtime; invoke the namespaced tool from outside the candidate")
	}
	if token == "" || root != s.RuntimeRoot {
		return fail()
	}
	path := filepath.Join(root, "invocation.json")
	if err := noSymlink(path); err != nil {
		return fail()
	}
	f, err := os.Open(path)
	if err != nil {
		return fail()
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return fail()
	}
	var lease invocationLease
	if err := json.NewDecoder(io.LimitReader(f, 4096)).Decode(&lease); err != nil {
		return fail()
	}
	if lease.Token != token || lease.Binary != s.Binary || lease.PID <= 0 {
		return fail()
	}
	birth, err := processBirth(lease.PID)
	if err != nil || birth != lease.Birth {
		return fail()
	}
	held, err := runtimeLockHeld(s.RuntimeRoot)
	if err != nil || !held {
		return fail()
	}
	return lease, true, nil
}

func leaseEnvironment(env []string, s Spec, lease invocationLease) []string {
	return append(env, leaseEnv+"="+lease.Token, leaseRootEnv+"="+s.RuntimeRoot)
}

func inspectInvocation(s Spec) (string, int, string) {
	path := filepath.Join(s.RuntimeRoot, "invocation.json")
	if err := noSymlink(path); err != nil {
		return "unknown", 0, ""
	}
	held, lockErr := runtimeLockHeld(s.RuntimeRoot)
	if lockErr != nil && !errors.Is(lockErr, os.ErrNotExist) {
		return "unknown", 0, ""
	}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		if held {
			return "unknown", 0, ""
		}
		return "idle", 0, ""
	}
	if err != nil {
		return "unknown", 0, ""
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return "unknown", 0, ""
	}
	var lease invocationLease
	if json.NewDecoder(io.LimitReader(f, 4096)).Decode(&lease) != nil {
		return "unknown", 0, ""
	}
	if !held {
		return "stale", 0, ""
	}
	birth, err := processBirth(lease.PID)
	if err != nil || birth != lease.Birth || lease.Binary != s.Binary || lease.Token == "" {
		return "unknown", 0, ""
	}
	return "active", lease.PID, lease.Binary
}

func malformedProcess(pid int) error {
	return fmt.Errorf("cannot identify candidate invocation process %d", pid)
}
