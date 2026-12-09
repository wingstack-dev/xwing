//go:build linux

package processowner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStopReleasesDeadOwnerButPreservesReusedPID(t *testing.T) {
	for _, mode := range []string{"dead", "reused", "payload", "incomplete", "previous-boot"} {
		options := ownerOptions(t)
		if err := os.MkdirAll(options.Root, 0o700); err != nil {
			t.Fatal(err)
		}
		boot, err := bootIdentity()
		if err != nil {
			t.Fatal(err)
		}
		pid := 2147483647
		if mode == "reused" || mode == "previous-boot" {
			pid = os.Getpid()
		}
		saved := record{Version: 1, ID: strings.Repeat("a", 32), Scope: options.Scope, Token: strings.Repeat("b", 64), Boot: boot, OwnerBirth: "not-the-current-start-time", Status: Status{Identity: Identity{OwnerPID: pid}}}
		if mode == "previous-boot" {
			saved.Boot = "previous-boot"
		}
		if mode == "payload" {
			own, err := snapshot(os.Getpid())
			if err != nil {
				t.Fatal(err)
			}
			saved.Status.PID = own.PID
			saved.Status.Birth = own.Birth
		}
		if mode == "incomplete" {
			saved.OwnerBirth = ""
		}
		ref := Reference{Path: filepath.Join(options.Root, saved.ID+".json"), Scope: options.Scope}
		if err := writeRecord(ref.Path, saved); err != nil {
			t.Fatal(err)
		}
		err = Stop(context.Background(), options, ref)
		if mode != "dead" && mode != "previous-boot" {
			if err == nil {
				t.Fatal("released an unsafe owner")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		status, err := Inspect(context.Background(), options, ref)
		if err != nil || !status.Complete || status.ExitKnown {
			t.Fatalf("status=%+v err=%v", status, err)
		}
	}
}
