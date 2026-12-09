//go:build !linux && !darwin

package toolruntime

import "os"

func openServiceArtifact(string) (*os.File, error) { return nil, errProcessPlatform }
func runningArtifactHash(processInfo) string       { return "" }
