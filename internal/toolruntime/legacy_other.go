//go:build !linux && !darwin

package toolruntime

import (
	"errors"
	"os"
)

func legacyInactive(s Spec) error {
	if _, err := os.Stat(s.RuntimeRoot); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return errors.New("legacy runtime inactivity cannot be verified on this platform")
}
