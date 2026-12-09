package main

import "testing"

// The commands in nudgeStaleSkip report or fix the version themselves, so a nudge
// on top of their own output is noise. `info` is the one that reads as optional:
// it prints a staleness field, which is exactly why it must not also print the hint.
func TestNudgeDueSkipsCommandsThatReportTheirOwnVersion(t *testing.T) {
	throttleRead := false
	due := func() bool { throttleRead = true; return true }

	if nudgeDue("info", "/source", due) {
		t.Error("info nudged; it already carries the staleness field in its own output")
	}
	for cmd := range nudgeStaleSkip {
		if nudgeDue(cmd, "/source", due) {
			t.Errorf("%s nudged", cmd)
		}
	}
	if throttleRead {
		t.Error("a skipped command read the notice throttle")
	}

	if !nudgeDue("env", "/source", due) {
		t.Error("env did not nudge")
	}
	if nudgeDue("env", "", due) {
		t.Error("nudged without a source checkout to compare against")
	}
}

func TestCandidateDelegationSkipsNoticeState(t *testing.T) {
	if nudgeDue("tool", "/source", func() bool { t.Fatal("candidate delegation read notice throttle"); return true }) {
		t.Fatal("candidate delegation allowed a nudge")
	}
}
