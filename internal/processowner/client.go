package processowner

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// Process keeps the provisional owner's lifeline until cleanup or explicit persistence.
type Process struct {
	ownerState *os.ProcessState
	ownerError error

	Reference Reference
	Identity  Identity
	options   Options
	life      *os.File
	process   *os.Process
	exited    chan struct{}
	streams   *stdio
}

// Start launches a protected command without exposing control descriptors to it.
func Start(ctx context.Context, cmd *exec.Cmd, options Options) (result *Process, resultErr error) {
	spawned := false
	defer func() {
		if resultErr != nil && !spawned {
			resultErr = &NotStartedError{Cause: resultErr}
		}
	}()
	var err error
	options, err = normalize(options)
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if err = Supported(); err != nil {
		return nil, err
	}
	if cmd == nil {
		return nil, errors.New("protected command is required")
	}
	if cmd.Err != nil {
		return nil, cmd.Err
	}
	if cmd.Process != nil || cmd.SysProcAttr != nil || len(cmd.ExtraFiles) != 0 || cmd.Cancel != nil || cmd.WaitDelay != 0 {
		return nil, errors.New("protected launch requires exec.Command without cancellation callbacks, wait delays, process attributes or extra descriptors")
	}
	if err = noSymlinks(options.Root); err != nil {
		return nil, err
	}
	if err = os.MkdirAll(options.Root, 0o700); err != nil {
		return nil, err
	}
	info, err := os.Stat(options.Root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("owner root must be an owner-only directory")
	}
	socketDir, err := os.MkdirTemp("/tmp", "xwing-owner-")
	if err != nil {
		return nil, err
	}
	token := make([]byte, 32)
	if _, err = rand.Read(token); err != nil {
		return nil, err
	}
	identity := make([]byte, 16)
	if _, err = rand.Read(identity); err != nil {
		return nil, err
	}
	id := hex.EncodeToString(identity)
	ref := Reference{Path: filepath.Join(options.Root, id+".json"), Scope: options.Scope}
	cfg := launch{RecordPath: ref.Path, Record: record{ID: id, Version: 1, Scope: options.Scope, Token: hex.EncodeToString(token), Socket: filepath.Join(socketDir, "control.sock")}, Path: cmd.Path, Args: cmd.Args, Env: cmd.Env, Dir: cmd.Dir, Grace: options.Grace, Force: options.Force}
	if cfg.Env == nil {
		cfg.Env = os.Environ()
	}
	if encoded, e := json.Marshal(cfg); e != nil || len(encoded) > (1<<20)-1024 {
		cleanupError("remove unused control directory", os.Remove(socketDir))
		return nil, errors.New("owner launch exceeds its 1 MiB limit")
	}
	if err = registerParent(ctx, &cfg, ref); err != nil {
		cleanupError("remove unused control directory", os.Remove(socketDir))
		return nil, err
	}
	cfg.Env = inheritedEnvironment(cfg.Env, ref)
	if options.Register != nil {
		if err = options.Register(ref); err != nil {
			cleanupError("remove unused control directory", os.Remove(socketDir))
			return nil, err
		}
	}
	if err = ctx.Err(); err != nil {
		cleanupError("remove unused control directory", os.Remove(socketDir))
		return nil, err
	}
	streams, err := newStdio(cmd)
	if err != nil {
		return nil, err
	}
	defer func() {
		if resultErr != nil {
			streams.close()
			joining, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			defer cancel()
			resultErr = errors.Join(resultErr, streams.finish(joining))
		}
	}()
	configRead, configWrite, err := os.Pipe()
	if err != nil {
		streams.close()
		return nil, err
	}
	lifeRead, lifeWrite, err := os.Pipe()
	if err != nil {
		configRead.Close()
		configWrite.Close()
		streams.close()
		return nil, err
	}
	readyRead, readyWrite, err := os.Pipe()
	if err != nil {
		configRead.Close()
		configWrite.Close()
		lifeRead.Close()
		lifeWrite.Close()
		streams.close()
		return nil, err
	}
	files := append(append([]*os.File{}, streams.files...), configRead, lifeRead, readyWrite)
	if err = ctx.Err(); err != nil {
		configRead.Close()
		configWrite.Close()
		lifeRead.Close()
		lifeWrite.Close()
		readyRead.Close()
		readyWrite.Close()
		return nil, err
	}
	stopStartup := context.AfterFunc(ctx, func() { configWrite.Close(); readyRead.Close(); lifeWrite.Close() })
	defer stopStartup()
	process, err := spawnOwner(files)
	configRead.Close()
	lifeRead.Close()
	readyWrite.Close()
	streams.childStarted()
	if err != nil {
		configWrite.Close()
		readyRead.Close()
		lifeWrite.Close()
		streams.close()
		return nil, err
	}
	spawned = true
	p := &Process{Reference: ref, options: options, life: lifeWrite, process: process, exited: make(chan struct{}), streams: streams}
	go func() { p.ownerState, p.ownerError = process.Wait(); close(p.exited) }()
	if err = initialRecord(&cfg, process.Pid); err == nil {
		err = writeRecord(ref.Path, cfg.Record)
	}
	if err != nil {
		configWrite.Close()
		readyRead.Close()
		p.close()
		return nil, &IncompleteError{ref.Path, "cannot persist launch ownership before dispatch"}
	}
	if err = configWrite.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
		configWrite.Close()
		readyRead.Close()
		p.close()
		return nil, &IncompleteError{ref.Path, "owner launch deadline unavailable"}
	}
	if err = json.NewEncoder(configWrite).Encode(cfg); err != nil {
		configWrite.Close()
		readyRead.Close()
		p.close()
		return nil, &IncompleteError{ref.Path, "owner launch handshake failed"}
	}
	configWrite.Close()
	if err = readyRead.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		readyRead.Close()
		p.close()
		return nil, &IncompleteError{ref.Path, "owner startup deadline unavailable"}
	}
	var ready response
	err = json.NewDecoder(io.LimitReader(readyRead, 64*1024)).Decode(&ready)
	readyRead.Close()
	if err == nil && ready.Error != "" {
		p.close()
		return nil, fmt.Errorf("protected owner startup: %s", ready.Error)
	}
	if err != nil {
		p.close()
		reason := "owner did not acknowledge startup"
		if ready.Error != "" {
			reason = ready.Error
		}
		return nil, &IncompleteError{ref.Path, reason}
	}
	p.Identity = ready.Status.Identity
	return p, nil
}

// Run preserves payload status and waits for acknowledged descendant cleanup.
func Run(ctx context.Context, cmd *exec.Cmd, options Options) (resultErr error) {
	p, err := Start(ctx, cmd, options)
	if err != nil {
		return err
	}
	confirmed := false
	defer func() {
		if !confirmed {
			p.streams.close()
		}
		joining, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		if ioErr := p.streams.finish(joining); ioErr != nil {
			resultErr = errors.Join(resultErr, ioErr)
		}
		if confirmed {
			select {
			case <-p.exited:
				if p.ownerError != nil || p.ownerState == nil || !p.ownerState.Success() {
					resultErr = fmt.Errorf("native owner exited unexpectedly after cleanup acknowledgement")
				}
			case <-joining.Done():
				resultErr = errors.Join(resultErr, errors.New("native owner did not exit after cleanup acknowledgement"))
			}
		}
		p.close()
	}()

	watching, cancelWatching := context.WithCancelCause(ctx)
	defer cancelWatching(nil)
	go func() {
		select {
		case failure := <-p.streams.failed:
			cancelWatching(failure)
		case <-watching.Done():
		}
	}()
	status, err := p.wait(watching)
	confirmed = status.Complete
	if watching.Err() != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), p.options.Grace+p.options.Force+3*time.Second)
		defer cancel()
		if stopErr := Stop(cleanup, p.options, p.Reference); stopErr != nil {
			return stopErr
		}
		confirmed = true
		status, err = inspect(cleanup, p.options, p.Reference, "status")
		if err == nil {
			return errors.Join(exitResult(status, p.Reference), context.Cause(watching))
		}
	}

	if err != nil {
		return err
	}
	return exitResult(status, p.Reference)
}

// Wait returns only after cleanup is acknowledged or reported incomplete.
func (p *Process) Wait(ctx context.Context) error {
	status, err := p.wait(ctx)
	if err != nil {
		return err
	}
	return exitResult(status, p.Reference)
}

func (p *Process) wait(ctx context.Context) (Status, error) {
	return inspect(ctx, p.options, p.Reference, "wait")
}

// Detach commits persistence after the caller has stored its own durable receipt.
func (p *Process) Detach(ctx context.Context) error {
	_, err := inspect(ctx, p.options, p.Reference, "detach")
	if err == nil {
		p.life.Close()
		p.life = nil
	}
	return err
}

// Close releases controller resources; a provisional owner's EOF triggers cleanup.
func (p *Process) Close() { p.close() }

func (p *Process) close() {
	if p.life != nil {
		p.life.Close()
		p.life = nil
	}
	if p.streams != nil {
		p.streams.close()
	}
}

// Inspect asks the retained owner, or reads its immutable completion acknowledgement.
func Inspect(ctx context.Context, options Options, ref Reference) (Status, error) {
	return inspect(ctx, options, ref, "status")
}

// Stop never signals a numeric process identity; the retained owner performs cleanup.
func Stop(ctx context.Context, options Options, ref Reference) error {
	status, err := inspect(ctx, options, ref, "stop")
	if err != nil {
		var incomplete *IncompleteError
		if errors.As(err, &incomplete) {
			return err
		}
		return &IncompleteError{RecordPath: ref.Path, Reason: err.Error()}
	}
	if !status.Complete {
		return &IncompleteError{ref.Path, status.Error}
	}
	return nil
}

func stopWithBudget(options Options, ref Reference) error {
	ctx, cancel := context.WithTimeout(context.Background(), options.Grace+options.Force+3*time.Second)
	defer cancel()
	return Stop(ctx, options, ref)
}

func inspect(ctx context.Context, options Options, ref Reference, action string) (Status, error) {
	options, err := normalize(options)
	if err != nil {
		return Status{}, err
	}
	saved, err := readRecord(options, ref)
	if err != nil {
		return Status{}, &IncompleteError{ref.Path, err.Error()}
	}
	if saved.Status.Complete {
		return saved.Status, nil
	}
	if err = verifyOwner(saved); err != nil {
		if action == "stop" {
			if released, releaseErr := releaseDeadOwner(saved); releaseErr == nil && released {
				saved.Status.Complete = true
				saved.Status.Phase = "released"
				saved.Status.PayloadAlive = false
				saved.Status.Error = ""
				if err := writeRecord(ref.Path, saved); err != nil {
					return saved.Status, err
				}
				return saved.Status, nil
			}
		}
		if covered, coverErr := coveredByAncestor(options, ref, saved, map[string]bool{}); coverErr == nil {
			return covered, nil
		}
		return saved.Status, &IncompleteError{ref.Path, err.Error()}
	}
	data, _ := json.Marshal(request{Token: saved.Token, Scope: saved.Scope, Action: action})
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
	client := &http.Client{Transport: transport}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://owner/control", bytes.NewReader(data))
	if err != nil {
		return Status{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		terminal, readErr := readRecord(options, ref)
		if readErr == nil && terminal.Status.Complete {
			return terminal.Status, nil
		}
		if readErr == nil {
			if covered, coverErr := coveredByAncestor(options, ref, terminal, map[string]bool{}); coverErr == nil {
				return covered, nil
			}
		}
		if ctx.Err() != nil {
			return Status{}, ctx.Err()
		}
		return saved.Status, &IncompleteError{ref.Path, "owner did not acknowledge the request"}
	}
	defer resp.Body.Close()
	var result response
	if err = json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&result); err != nil {
		return Status{}, &IncompleteError{ref.Path, "invalid owner response"}
	}
	if resp.StatusCode != http.StatusOK || result.Error != "" {
		return result.Status, &IncompleteError{ref.Path, result.Error}
	}
	return result.Status, nil
}

func exitResult(status Status, ref Reference) error {
	if !status.Complete {
		return &IncompleteError{ref.Path, status.Error}
	}
	if status.StartError != "" {
		return fmt.Errorf("launch candidate: %s", status.StartError)
	}
	if !status.ExitKnown {
		return fmt.Errorf("candidate exit status unavailable; owner record: %s", ref.Path)
	}
	if status.ExitCode != 0 {
		return &ExitError{Code: status.ExitCode, Signal: status.Signal}
	}
	return nil
}
