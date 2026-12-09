//go:build linux

package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/wingstack-dev/xwing/internal/gitenv"
)

func TestServeProcessHandleRejectsChangedIdentity(t *testing.T) {
	fd, err := unix.PidfdOpen(os.Getpid(), 0)
	if err != nil {
		t.Fatal(err)
	}
	handle := &serveHandle{fd: fd}
	defer handle.close()
	receipt, err := identifyServeProcess(handle, os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	verified, err := openServeProcess(receipt)
	if err != nil || verified == nil {
		t.Fatalf("valid process identity: %v", err)
	}
	verified.close()
	for _, change := range []func(*serveReceipt){func(r *serveReceipt) { r.Birth = "different" }, func(r *serveReceipt) { r.Build.SHA256 = "different" }} {
		changed := receipt
		change(&changed)
		verified, err = openServeProcess(changed)
		if verified != nil {
			verified.close()
			t.Fatal("retained handle for mismatched identity")
		}
		if err == nil {
			t.Fatal("accepted mismatched identity")
		}
	}
	receipt.Boot = "previous-boot"
	verified, err = openServeProcess(receipt)
	if verified != nil || err != nil {
		t.Fatalf("previous boot should be stopped: %v", err)
	}
}

func TestServeProvisionalStartupExitsWhenStarterDisappears(t *testing.T) {
	binary := buildXwing(t)
	root := t.TempDir()
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, binary, "serve", "run", "--addr", "127.0.0.1:0")
	command.Env = append(gitenv.Environ(), "XWING_HOME="+root, serveReadyEnvironment+"="+filepath.Join(root, "ready.json"))
	command.ExtraFiles = []*os.File{read}
	if err = command.Start(); err != nil {
		write.Close()
		t.Fatal(err)
	}
	read.Close()
	write.Close()
	if err = command.Wait(); err != nil {
		t.Fatalf("provisional startup did not exit cleanly: %v", err)
	}
	if ctx.Err() != nil {
		t.Fatal("provisional server outlived its starter")
	}
}
