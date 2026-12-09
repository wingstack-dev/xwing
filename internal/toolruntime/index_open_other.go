//go:build !linux && !darwin

package toolruntime

import "os"

func openIndexFile(string) (*os.File, error) {
	return nil, errProcessPlatform
}
