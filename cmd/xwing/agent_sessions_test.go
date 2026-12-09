package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/wingstack-dev/xwing/internal/env"
)

func TestAgentSessionIsRecordedOnceAndSurfaced(t *testing.T) {
	bin := buildXwing(t)
	t.Setenv("XWING_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XWING_SOURCE_DIR", t.TempDir())
	session, _, err := env.CreateSession("agent-attribution", "", env.FreshnessOff, env.PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		t.Helper()
		command := exec.Command(bin, args...)
		command.Dir = env.SessionPath(session.ID)
		command.Env = append(os.Environ(), "CLAUDE_CODE_SESSION_ID=claude-session-1", "AI_AGENT=claude-code_test_agent")
		out, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("xwing %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	run("env", "current", "--path")
	run("env", "current", "--path")

	events, err := env.ReadEvents(session.ID, time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	recorded := 0
	for _, event := range events {
		if event.Type == "agent.session" {
			recorded++
			if event.Agent == nil || *event.Agent != (env.AgentIdentity{Harness: "claude-code", Session: "claude-session-1"}) {
				t.Fatalf("event = %+v", event)
			}
		}
	}
	if recorded != 1 {
		t.Fatalf("agent.session events = %d: %+v", recorded, events)
	}

	var context struct {
		AgentSessions []env.AgentSession `json:"agent_sessions"`
	}
	if err := json.Unmarshal([]byte(run("env", "context", "-o", "json")), &context); err != nil {
		t.Fatal(err)
	}
	if len(context.AgentSessions) != 1 || context.AgentSessions[0].Session != "claude-session-1" {
		t.Fatalf("agent_sessions = %+v", context.AgentSessions)
	}
	if out := run("env", "context", "-o", "pretty"); !strings.Contains(out, "claude --resume claude-session-1") {
		t.Fatalf("context output lacks resume hint:\n%s", out)
	}
	if out := run("env", "activity", "-o", "pretty"); !strings.Contains(out, "agent=claude-code session=claude-session-1") {
		t.Fatalf("activity output lacks agent:\n%s", out)
	}
}

func TestSessionReferenceAttributesAgentOutsideTheEnvironment(t *testing.T) {
	bin := buildXwing(t)
	t.Setenv("XWING_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XWING_SOURCE_DIR", t.TempDir())
	target, _, err := env.CreateSession("targeted", "", env.FreshnessOff, env.PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	bystander, _, err := env.CreateSession("bystander", "", env.FreshnessOff, env.PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		command := exec.Command(bin, args...)
		command.Dir = outside
		command.Env = append(os.Environ(), "CLAUDE_CODE_SESSION_ID=lead-session", "AI_AGENT=claude-code_test_agent")
		if out, err := command.CombinedOutput(); err != nil {
			t.Fatalf("xwing %v: %v\n%s", args, err, out)
		}
	}
	presence := func(id string) int {
		t.Helper()
		agents, err := env.AgentSessions(id)
		if err != nil {
			t.Fatal(err)
		}
		return len(agents)
	}

	run("env", "list", "-o", "json")
	run("switch", "-o", "json")
	if presence(target.ID)+presence(bystander.ID) != 0 {
		t.Fatalf("listing environments attributed the agent")
	}

	run("env", "activity", "--session", "targeted", "-o", "json")
	if presence(target.ID) != 0 {
		t.Fatalf("reading the activity log attributed the agent")
	}
	run("env", "context", "--session", "targeted", "-o", "json")
	run("env", "context", "--session", "targeted", "-o", "json")
	events, err := env.ReadEvents(target.ID, time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Type != "agent.session" || *events[0].Agent != (env.AgentIdentity{Harness: "claude-code", Session: "lead-session"}) {
		t.Fatalf("target events = %+v", events)
	}
	if presence(bystander.ID) != 0 {
		t.Fatalf("the bystander environment was attributed")
	}
}
