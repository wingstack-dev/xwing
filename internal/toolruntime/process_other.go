//go:build !linux && !darwin

package toolruntime

import (
	"context"
	"errors"
)

var errProcessPlatform = errors.New("candidate process inspection is unavailable on this platform")

func runtimeLockHeld(string) (bool, error) { return false, errProcessPlatform }
func processBirth(int) (string, error)     { return "", errProcessPlatform }

func lockRuntime(context.Context, string) (func(), error) { return nil, errProcessPlatform }
func legacyServiceAlive(processInfo) (bool, error)        { return false, errProcessPlatform }
