//go:build !linux

package processowner

import (
	"errors"
	"net"
	"os"
)

var unsupported = errors.New("protected candidate execution and install hooks require Linux pidfds and child-subreaper support; metadata and help remain available")

func Supported() error                           { return unsupported }
func spawnOwner([]*os.File) (*os.Process, error) { return nil, unsupported }
func openRecord(path string) (*os.File, error)   { return os.Open(path) }
func verifyOwner(record) error                   { return unsupported }
func verifyPeer(net.Conn, record) error          { return unsupported }
func Main() int                                  { return 2 }

func initialRecord(*launch, int) error { return unsupported }

func releaseDeadOwner(record) (bool, error) { return false, unsupported }
