package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/wingstack-dev/xwing/internal/env"
)

// Catalog states derived from the lifecycle assessment instead of recorded
// health. They combine with recorded states in the state filter.
const (
	dashboardCleanupBlocked = "cleanup-blocked"
	dashboardDueSoon        = "due-soon"
)

// dashboardDueSoonWindow is how far ahead the due-soon state looks for an
// environment's next automatic archive or deletion.
const dashboardDueSoonWindow = 24 * time.Hour

func dashboardLifecycleState(state string) bool {
	return state == dashboardCleanupBlocked || state == dashboardDueSoon
}

// dashboardInState reports whether a catalog entry has a recorded health or
// an assessed lifecycle state. An unassessed entry has no lifecycle state.
func dashboardInState(s dashboardSession, state string, now time.Time) bool {
	if s.Health == state {
		return true
	}
	if s.Lifecycle == nil {
		return false
	}
	switch state {
	case dashboardCleanupBlocked:
		return s.Lifecycle.Blocked != ""
	case dashboardDueSoon:
		return dashboardDueWithinWindow(*s.Lifecycle, now)
	}
	return false
}

func dashboardDueSoonFor(window time.Duration) time.Duration {
	if window > 0 && window/2 < dashboardDueSoonWindow {
		return window / 2
	}
	return dashboardDueSoonWindow
}

func dashboardDueWithinWindow(l env.Lifecycle, now time.Time) bool {
	due, err := time.Parse(time.RFC3339, l.DueAt)
	if err != nil {
		return false
	}
	lookahead := dashboardDueSoonWindow
	if since, err := time.Parse(time.RFC3339, l.Since); err == nil {
		lookahead = dashboardDueSoonFor(due.Sub(since))
	}
	return due.Before(now.Add(lookahead))
}

// dashboardRuledOut reports whether recorded times alone show that s cannot be
// in a lifecycle state, so the catalog skips reading events and Git for it.
// Manifest activity never exceeds the assessed activity, so an archive due
// date computed from it is the earliest possible one.
func dashboardRuledOut(s env.Session, state string, now time.Time) bool {
	if s.Status == "archived" {
		return state == dashboardDueSoon && !dashboardDueWithinWindow(env.ScheduleLifecycle(s, now), now)
	}
	activity := env.ManifestActivity(s)
	if activity.IsZero() || len(s.Repositories)+len(s.References) == 0 {
		return false
	}
	archiveAfter, err := env.AutoArchiveAfter()
	if err != nil {
		return false
	}
	horizon := now
	if state == dashboardDueSoon {
		horizon = now.Add(dashboardDueSoonFor(archiveAfter))
	}
	return horizon.Before(activity.Add(archiveAfter))
}

// dashboardAssess fills the lifecycle of each entry that has none and that
// include accepts.
func dashboardAssess(entries []dashboardSession, include func(env.Session) bool, now time.Time) {
	var sessions []env.Session
	var pending []int
	for i, entry := range entries {
		if entry.Lifecycle == nil && include(entry.Session) {
			sessions = append(sessions, entry.Session)
			pending = append(pending, i)
		}
	}
	lifecycles := sessionLifecycles(sessions, now)
	for _, i := range pending {
		l := lifecycles[entries[i].ID]
		entries[i].Lifecycle = &l
	}
}

// dashboardUntil describes how long until a due time, or that it is due.
func dashboardUntil(value string) string {
	at, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return ""
	}
	d := time.Until(at)
	switch {
	case d <= 0:
		return "due now"
	case d < time.Hour:
		return fmt.Sprintf("in %dm", int(d.Minutes())+1)
	case d < 24*time.Hour:
		return fmt.Sprintf("in %dh", int(d.Hours()))
	}
	return fmt.Sprintf("in %dd", int(d.Hours()/24))
}

// dashboardKeepActiveTask records entry into an environment, which the
// lifecycle counts as activity, so automatic archiving waits its full period
// again. It runs in process because env enter also refreshes repositories and
// runs entry hooks.
func dashboardKeepActiveTask(values url.Values) (dashboardTask, error) {
	if values.Get("action") != "keep-active" {
		return nil, nil
	}
	if err := dashboardCheckValues(values); err != nil {
		return nil, err
	}
	id := strings.TrimPrefix(strings.TrimSpace(values.Get("session")), "id:")
	if id == "" {
		return nil, fmt.Errorf("keep-active requires session")
	}
	return func(context.Context) (string, []string, error) {
		s, err := env.MarkEntered(immutableSessionRef(id))
		if err != nil {
			return "", nil, err
		}
		recordWorkspaceEvent(s, "environment.entered", "", map[string]string{"via": "dashboard.keep-active"})
		l := env.ScheduleLifecycle(s, time.Now())
		if len(l.Blockers) > 0 {
			return fmt.Sprintf("Recorded activity for #%03d. Automatic archiving is blocked: %s", s.Number, strings.Join(l.Blockers, "; ")), nil, nil
		}
		return fmt.Sprintf("Recorded activity for #%03d. It archives automatically after %s unless it is used again.", s.Number, calendarDay(l.DueAt)), nil, nil
	}, nil
}

// dashboardGCPreview is the dry-run result of xwing env gc.
type dashboardGCPreview struct {
	Summary    gcSummary                `json:"summary"`
	Candidates []env.LifecycleCandidate `json:"candidates"`
}

func dashboardPreviewGC(ctx context.Context, binary string) (dashboardGCPreview, error) {
	preview := dashboardGCPreview{Candidates: []env.LifecycleCandidate{}}
	output, err := dashboardCLIOutput(ctx, binary, []string{"env", "gc", "-o", "json"})
	if err != nil {
		return preview, fmt.Errorf("inspect cleanup: %w", err)
	}
	lines := bufio.NewScanner(strings.NewReader(output))
	lines.Buffer(make([]byte, 0, 64<<10), 64<<10)
	if !lines.Scan() {
		return preview, fmt.Errorf("cleanup preview is empty")
	}
	if err := json.Unmarshal(lines.Bytes(), &preview.Summary); err != nil {
		return preview, fmt.Errorf("decode cleanup summary: %w", err)
	}
	for lines.Scan() {
		var candidate env.LifecycleCandidate
		if err := json.Unmarshal(lines.Bytes(), &candidate); err != nil {
			return preview, fmt.Errorf("decode cleanup candidate: %w", err)
		}
		preview.Candidates = append(preview.Candidates, candidate)
	}
	return preview, lines.Err()
}
