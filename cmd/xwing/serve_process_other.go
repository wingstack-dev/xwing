//go:build !linux

package main

import (
	"context"
	"errors"
	"os/exec"
)

type serveHandle struct{}

func serveProcessSupported() error {
	return errors.New("managed dashboard lifecycle requires Linux pidfds; use serve run in the foreground")
}
func startServeCommand(*exec.Cmd) (*serveHandle, error)   { return nil, serveProcessSupported() }
func openServeProcess(serveReceipt) (*serveHandle, error) { return nil, serveProcessSupported() }
func identifyServeProcess(*serveHandle, int) (serveReceipt, error) {
	return serveReceipt{}, serveProcessSupported()
}
func (*serveHandle) close()                     {}
func (*serveHandle) alive() (bool, error)       { return false, serveProcessSupported() }
func (*serveHandle) stop(context.Context) error { return serveProcessSupported() }
