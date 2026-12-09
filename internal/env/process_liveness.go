package env

type processLiveness uint8

const (
	processUnknown processLiveness = iota
	processLive
	processDead
)

func processCanStillOwnLock(pid int) bool {
	return processMayBeAlive(platformProcessLiveness(pid))
}

func processMayBeAlive(state processLiveness) bool {
	return state != processDead
}

func windowsExitCodeLiveness(exitCode uint32, err error) processLiveness {
	const stillActive = 259
	if err != nil {
		return processUnknown
	}
	if exitCode == stillActive {
		return processLive
	}
	return processDead
}
