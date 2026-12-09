package main

import (
	"github.com/wingstack-dev/xwing/internal/buildmeta"
)

func versionString() string {
	s := "xwing " + Version
	commit, buildTime, dirty := buildVCS()
	if commit == "" {
		return s
	}
	short := commit
	if len(short) > 12 {
		short = short[:12]
	}
	s += " (" + short
	if dirty {
		s += "-dirty"
	}
	if buildTime != "" {
		s += ", " + buildTime
	}
	s += ")"
	return s
}

func buildVCS() (commit, buildTime string, dirty bool) {
	return buildmeta.Read()
}
