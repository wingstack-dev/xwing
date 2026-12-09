// Package staleness compares the running binary's build commit against a local
// source checkout and produces a one-line nudge when the binary has fallen behind.
// Detection, not automation: it never rebuilds or pulls.
package staleness

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/wingstack-dev/xwing/internal/gitenv"
)

// Check returns a one-line nudge when the binary built from binaryRev has fallen
// behind the checkout at dir, or "" when there is nothing to say. It never errors
// and stays silent on an unset dir, an unstamped or dirty build, an unreadable
// checkout, or a current binary: staleness detection must never affect the command
// the user ran. tool is the CLI name in the "run: <tool> update" hint.
func Check(tool, dir, binaryRev string, dirty bool) string {
	return check(tool, dir, binaryRev, dirty, gitBehind)
}

// aheadBy is split out so Check can be tested without a real repository.
type aheadBy func(dir, binaryRev string) (head string, behind int, err error)

func check(tool, dir, binaryRev string, dirty bool, ahead aheadBy) string {
	if dir == "" || binaryRev == "" || dirty {
		return ""
	}
	head, behind, err := ahead(dir, binaryRev)
	// safety: behind <= 0 covers current, a binary ahead of the checkout, and a binaryRev the
	// checkout does not know.
	if err != nil || behind <= 0 {
		return ""
	}
	return Message(tool, dir, binaryRev, head, behind)
}

// Message is exported so callers can render the nudge without going through git.
func Message(tool, dir, binaryRev, head string, behind int) string {
	unit := "commits"
	if behind == 1 {
		unit = "commit"
	}
	return fmt.Sprintf("%s: binary is %d %s behind %s (%s → %s) - run: %s update",
		tool, behind, unit, dir, short(binaryRev), short(head), tool)
}

func short(rev string) string {
	if len(rev) > 12 {
		return rev[:12]
	}
	return rev
}

// gitBehind reports an uncomputable count (binaryRev not present in the checkout)
// as 0, so the caller stays silent rather than guessing.
func gitBehind(dir, binaryRev string) (head string, behind int, err error) {
	head, err = gitOut(dir, "rev-parse", "HEAD")
	if err != nil {
		return "", 0, err
	}
	count, err := gitOut(dir, "rev-list", "--count", binaryRev+"..HEAD")
	if err != nil {
		return head, 0, nil
	}
	n, err := strconv.Atoi(count)
	if err != nil {
		return head, 0, nil
	}
	return head, n, nil
}

func gitOut(dir string, args ...string) (string, error) {
	cmd := gitenv.Command(dir, args...)
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}
