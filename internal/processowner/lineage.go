package processowner

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const ContextEnvironment = "XWING_PROCESS_OWNER"

type parentLink struct {
	Parent      Reference `json:"parent"`
	Certificate string    `json:"certificate"`
}
type registration struct {
	ParentID    string    `json:"parent_id"`
	ParentPID   int       `json:"parent_pid"`
	ParentBirth string    `json:"parent_birth"`
	Boot        string    `json:"boot"`
	ChildID     string    `json:"child_id"`
	ChildHash   string    `json:"child_hash"`
	Child       Reference `json:"child"`
}

func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func registerParent(ctx context.Context, cfg *launch, child Reference) error {
	raw := os.Getenv(ContextEnvironment)
	if raw == "" {
		return nil
	}
	var parent Reference
	if len(raw) > 8192 || json.Unmarshal([]byte(raw), &parent) != nil {
		return errors.New("invalid enclosing owner reference")
	}
	options := Options{Root: filepath.Dir(parent.Path), Scope: parent.Scope}
	saved, err := readRecord(options, parent)
	if err != nil {
		return err
	}
	if saved.Status.Complete {
		return errors.New("enclosing owner already completed")
	}
	if err = verifyOwner(saved); err != nil {
		return err
	}
	req := request{Token: saved.Token, Scope: saved.Scope, Action: "register", ChildID: cfg.Record.ID, ChildHash: tokenHash(cfg.Record.Token), Child: child}
	reply, err := ownerRequest(ctx, saved, req)
	if err != nil {
		return err
	}
	if reply.Error != "" {
		return errors.New(reply.Error)
	}
	expected := filepath.Join(options.Root, saved.ID+"-"+cfg.Record.ID+".bind")
	if reply.Certificate != expected {
		return errors.New("enclosing owner returned an invalid registration")
	}
	cfg.Record.Parent = &parentLink{Parent: parent, Certificate: expected}
	return nil
}

func ownerRequest(ctx context.Context, saved record, req request) (response, error) {
	var result response
	data, err := json.Marshal(req)
	if err != nil {
		return result, err
	}
	transport := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		connection, err := (&net.Dialer{}).DialContext(ctx, "unix", saved.Socket)
		if err != nil {
			return nil, err
		}
		if err = verifyPeer(connection, saved); err != nil {
			cleanupError("close refused control connection", connection.Close())
			return nil, err
		}
		return connection, nil
	}}
	defer transport.CloseIdleConnections()
	message, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://owner/control", bytes.NewReader(data))
	if err != nil {
		return result, err
	}
	response, err := (&http.Client{Transport: transport}).Do(message)
	if err != nil {
		return result, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return result, errors.New("owner refused the control request")
	}
	if err = json.NewDecoder(io.LimitReader(response.Body, 64*1024)).Decode(&result); err != nil {
		return result, errors.New("invalid owner control response")
	}
	return result, nil
}

func inheritedEnvironment(environment []string, ref Reference) []string {
	result := make([]string, 0, len(environment)+1)
	for _, entry := range environment {
		if !strings.HasPrefix(entry, ContextEnvironment+"=") {
			result = append(result, entry)
		}
	}
	encoded, _ := json.Marshal(ref)
	return append(result, ContextEnvironment+"="+string(encoded))
}

func coveredByAncestor(options Options, ref Reference, saved record, seen map[string]bool) (Status, error) {
	if saved.Status.Complete {
		return saved.Status, nil
	}
	if saved.Parent == nil || len(seen) >= 64 || seen[ref.Path] {
		return Status{}, errors.New("no verified enclosing cleanup acknowledgement")
	}
	seen[ref.Path] = true
	parent, err := registeredParent(ref, saved)
	if err != nil {
		return Status{}, err
	}
	parentRef := saved.Parent.Parent
	parentOptions := Options{Root: filepath.Dir(parentRef.Path), Scope: parentRef.Scope}
	parentStatus, err := coveredByAncestor(parentOptions, parentRef, parent, seen)
	if err != nil || !parentStatus.Complete {
		return Status{}, errors.New("enclosing cleanup is not acknowledged")
	}
	result := saved.Status
	result.Complete = true
	result.PayloadAlive = false
	result.Phase = "covered"
	result.Error = ""
	result.Remaining = 0
	result.CoveredBy = parentRef.Path
	return result, nil
}

func registeredParent(ref Reference, saved record) (record, error) {
	if saved.Parent == nil {
		return record{}, errors.New("enclosing registration is missing")
	}
	parentRef := saved.Parent.Parent
	parentOptions := Options{Root: filepath.Dir(parentRef.Path), Scope: parentRef.Scope}
	parent, err := readRecord(parentOptions, parentRef)
	if err != nil {
		return record{}, err
	}
	expected := filepath.Join(parentOptions.Root, parent.ID+"-"+saved.ID+".bind")
	if saved.Parent.Certificate != expected {
		return record{}, errors.New("enclosing owner registration path changed")
	}
	if err := noSymlinks(expected); err != nil {
		return record{}, err
	}
	file, err := openRecord(expected)
	if err != nil {
		return record{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || info.Size() > 8192 {
		return record{}, errors.New("enclosing registration is not private bounded metadata")
	}
	var binding registration
	if err = json.NewDecoder(io.LimitReader(file, 8193)).Decode(&binding); err != nil {
		return record{}, errors.New("enclosing registration is invalid")
	}
	if binding.ParentID != parent.ID || binding.ParentPID != parent.Status.OwnerPID || binding.ParentBirth != parent.OwnerBirth || binding.Boot != parent.Boot || binding.ChildID != saved.ID || binding.ChildHash != tokenHash(saved.Token) || binding.Child != ref {
		return record{}, errors.New("enclosing registration does not match this owner generation")
	}

	return parent, nil
}
