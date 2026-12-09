package main

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/wingstack-dev/xwing/internal/config"
	"github.com/wingstack-dev/xwing/internal/env"
)

// maintainAgentScript runs gc before the pass and keeps only the last run's
// output, so the log never grows. Paths arrive as arguments, never as script text.
const maintainAgentScript = `xwing="$1"; log="$2"; { "$xwing" env gc --apply --defer-when-busy -o plain; "$xwing" env maintain --defer-when-busy -o plain; } >"$log" 2>&1`

func maintainAgentPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents", maintainUnit+".plist"), nil
}

// maintainAgent renders the launchd property list that runs the scheduled pass
// every intervalHours at background priority.
func maintainAgent(exe, path, xwingHome, log string, intervalHours int) string {
	escape := func(text string) string {
		var b bytes.Buffer
		_ = xml.EscapeText(&b, []byte(text))
		return b.String()
	}
	var args strings.Builder
	for _, arg := range []string{"/bin/sh", "-c", maintainAgentScript, maintainUnit, exe, log} {
		fmt.Fprintf(&args, "\t\t<string>%s</string>\n", escape(arg))
	}
	environment := fmt.Sprintf("\t\t<key>PATH</key>\n\t\t<string>%s</string>\n", escape(path))
	if xwingHome != "" {
		environment += fmt.Sprintf("\t\t<key>XWING_HOME</key>\n\t\t<string>%s</string>\n", escape(xwingHome))
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<!-- Installed by xwing env maintain --install-timer -->
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>%s</string>
	<key>ProgramArguments</key>
	<array>
%s	</array>
	<key>EnvironmentVariables</key>
	<dict>
%s	</dict>
	<key>StartInterval</key>
	<integer>%d</integer>
	<key>ProcessType</key>
	<string>Background</string>
	<key>LowPriorityIO</key>
	<true/>
	<key>Nice</key>
	<integer>10</integer>
</dict>
</plist>
`, maintainUnit, args.String(), environment, intervalHours*3600)
}

func installMaintainAgent(w io.Writer, limits config.Maintenance) error {
	plist, err := maintainAgentPath()
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	log := filepath.Join(env.Home(), "maintain-scheduled.log")
	body := maintainAgent(exe, timerPath(exe, goToolchainBin(), dockerBin()), os.Getenv("XWING_HOME"), log, limits.IntervalHours)
	for _, dir := range []string{filepath.Dir(plist), env.Home()} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	if err := os.WriteFile(plist, []byte(body), 0o644); err != nil {
		return err
	}
	// safety: bootstrap refuses a loaded label, so a reinstall replaces the running agent.
	_ = launchctl("bootout", launchdDomain()+"/"+maintainUnit)
	if err := launchctl("bootstrap", launchdDomain(), plist); err != nil {
		_ = os.Remove(plist)
		return err
	}
	fmt.Fprintf(w, "installed launchd agent %s (every %dh) running %s env gc --apply and env maintain; last run in %s\n", maintainUnit, limits.IntervalHours, exe, log)
	return nil
}

func removeMaintainAgent(w io.Writer) error {
	plist, err := maintainAgentPath()
	if err != nil {
		return err
	}
	_ = launchctl("bootout", launchdDomain()+"/"+maintainUnit)
	if err := os.Remove(plist); err != nil && !os.IsNotExist(err) {
		return err
	}
	fmt.Fprintf(w, "removed launchd agent %s\n", maintainUnit)
	return nil
}

func launchdDomain() string { return fmt.Sprintf("gui/%d", os.Getuid()) }

func launchctl(args ...string) error {
	out, err := exec.Command("launchctl", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("launchctl %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}
