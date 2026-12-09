package toolruntime

import (
	"fmt"
	"os"
	"syscall"
)

func runningArtifactHash(info processInfo) string {
	if alive, err := ownedServiceAlive(info); err != nil || !alive {
		return ""
	}
	f, err := os.OpenFile(fmt.Sprintf("/proc/%d/exe", info.PID), os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return ""
	}
	defer f.Close()
	digest := hashServiceArtifact(f)
	if birth, err := processBirth(info.PID); err != nil || birth != info.Birth {
		return ""
	}
	return digest
}
