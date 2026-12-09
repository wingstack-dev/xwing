package main

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/wingstack-dev/xwing/internal/env"
)

// lifecycleHealth replaces an archive's health with the code of whatever
// blocks its automatic deletion.
func lifecycleHealth(health string, l env.Lifecycle) string {
	if health == "archived" && l.Blocked != "" {
		return l.Blocked
	}
	return health
}

// lifecycleSummary describes an environment's next automatic step in one line.
// Blockers are listed separately by callers.
func lifecycleSummary(l env.Lifecycle) string {
	noun, verb, since := "archiving", "archives", "last activity"
	switch l.Action {
	case env.LifecycleDelete:
		noun, verb, since = "deletion", "deletes", "archived"
	case env.LifecycleReclaim:
		noun, verb, since = "reclaiming of an interrupted creation", "reclaims", "interrupted"
	}
	switch {
	case l.DueAt == "":
		return "not scheduled for automatic " + noun
	case l.Eligible():
		return fmt.Sprintf("due for automatic %s since %s; runs at the next environment creation or xwing env gc --apply", noun, calendarDay(l.DueAt))
	case l.Due:
		return fmt.Sprintf("due for automatic %s since %s but blocked", noun, calendarDay(l.DueAt))
	case len(l.Blockers) > 0:
		return fmt.Sprintf("%s automatically after %s (%s %s) once unblocked", verb, calendarDay(l.DueAt), since, calendarDay(l.Since))
	default:
		return fmt.Sprintf("%s automatically after %s (%s %s)", verb, calendarDay(l.DueAt), since, calendarDay(l.Since))
	}
}

func calendarDay(stamp string) string {
	if at, err := time.Parse(time.RFC3339, stamp); err == nil {
		return at.Local().Format(time.DateOnly)
	}
	return stamp
}

func lifecyclePreview(l env.Lifecycle) string {
	var body strings.Builder
	fmt.Fprintf(&body, "\nLifecycle\n  %s\n", lifecycleSummary(l))
	for _, blocker := range l.Blockers {
		fmt.Fprintf(&body, "  blocked: %s\n", blocker)
	}
	return body.String()
}

// sessionLifecycles assesses sessions concurrently, because each assessment
// reads the activity log and runs git in every worktree.
func sessionLifecycles(sessions []env.Session, now time.Time) map[string]env.Lifecycle {
	results := make([]env.Lifecycle, len(sessions))
	var wg sync.WaitGroup
	slots := make(chan struct{}, runtime.NumCPU())
	for i, s := range sessions {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			results[i] = env.AssessLifecycle(s, now)
		}()
	}
	wg.Wait()
	lifecycles := make(map[string]env.Lifecycle, len(sessions))
	for i, s := range sessions {
		lifecycles[s.ID] = results[i]
	}
	return lifecycles
}
