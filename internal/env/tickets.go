package env

import (
	"encoding/json"
	"os/exec"
	"strings"
)

// TicketStatus asks the optional bitwing ledger for a ticket's state. A
// missing binary, a nonzero exit, or unreadable output is "": xwing does not
// require an external tracker, so a caller that reports "" says it could not
// tell.
func TicketStatus(key string) string {
	_, status, _ := BitwingTicket(key)
	return status
}

// BitwingTicket reads a ticket's title and status from the optional bitwing
// ledger; ok is false when bitwing is missing or does not know the key.
func BitwingTicket(key string) (title, status string, ok bool) {
	if strings.TrimSpace(key) == "" {
		return "", "", false
	}
	binary, err := exec.LookPath("bitwing")
	if err != nil {
		return "", "", false
	}
	cmd := exec.CommandContext(gitContext(), binary, "ticket", "show", "-i", key, "-o", "json")
	cmd.WaitDelay = gitWaitDelay
	out, err := cmd.Output()
	if err != nil {
		return "", "", false
	}
	var payload struct {
		Title  string `json:"title"`
		Status string `json:"status"`
	}
	if json.Unmarshal(out, &payload) != nil {
		return "", "", false
	}
	return payload.Title, payload.Status, true
}
