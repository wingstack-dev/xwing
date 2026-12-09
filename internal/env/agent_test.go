package env

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDetectAgentPrefersResumableSessions(t *testing.T) {
	cases := []struct {
		name string
		vars map[string]string
		want *AgentIdentity
	}{
		{"none", map[string]string{}, nil},
		{"explicit xwing harness", map[string]string{"XWING_AGENT_HARNESS": "antigravity", "XWING_AGENT_SESSION": "conv-1", "CLAUDE_CODE_SESSION_ID": "c1"}, &AgentIdentity{Harness: "antigravity", Session: "conv-1"}},
		{"explicit xwing harness without session", map[string]string{"XWING_AGENT_HARNESS": "opencode"}, &AgentIdentity{Harness: "opencode"}},
		{"claude code", map[string]string{"CLAUDE_CODE_SESSION_ID": "c1", "AI_AGENT": "claude-code_2-1-267_agent"}, &AgentIdentity{Harness: "claude-code", Session: "c1"}},
		{"codex thread", map[string]string{"CODEX_THREAD_ID": "t1", "CODEX_SESSION_ID": "s1"}, &AgentIdentity{Harness: "codex", Session: "t1"}},
		{"codex session", map[string]string{"CODEX_SESSION_ID": "s1"}, &AgentIdentity{Harness: "codex", Session: "s1"}},
		{"other harness", map[string]string{"AI_AGENT": "cursor"}, &AgentIdentity{Harness: "cursor"}},
		{"other harness with session", map[string]string{"AI_AGENT": "pi", "AI_AGENT_SESSION_ID": "pi-42"}, &AgentIdentity{Harness: "pi", Session: "pi-42"}},
		{"blank values", map[string]string{"XWING_AGENT_HARNESS": " ", "CLAUDE_CODE_SESSION_ID": " ", "AI_AGENT": ""}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := DetectAgent(func(name string) string { return tc.vars[name] })
			if (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
				t.Fatalf("DetectAgent = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestForgetAgentClearsAllAgentVariables(t *testing.T) {
	for _, name := range agentVariables {
		t.Setenv(name, "value-"+name)
	}
	ForgetAgent()
	if got := DetectAgent(os.Getenv); got != nil {
		t.Fatalf("DetectAgent after ForgetAgent = %+v, want nil", got)
	}
	for _, name := range agentVariables {
		if v := os.Getenv(name); v != "" {
			t.Fatalf("%s = %q after ForgetAgent, want empty", name, v)
		}
	}
}

func TestRecordEventStampsDetectedAgent(t *testing.T) {
	t.Setenv("XWING_HOME", t.TempDir())
	id := "stamped-session"
	if _, err := RecordEvent(id, "environment.created", "", nil); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CODE_SESSION_ID", "claude-1")
	if _, err := RecordEvent(id, "branch.renamed", "api", nil); err != nil {
		t.Fatal(err)
	}
	events, err := ReadEvents(id, time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].Agent == nil || *events[0].Agent != (AgentIdentity{Harness: "claude-code", Session: "claude-1"}) || events[1].Agent != nil {
		t.Fatalf("events = %+v", events)
	}
}

func TestRecordAgentPresenceRecordsEachAgentOnce(t *testing.T) {
	t.Setenv("XWING_HOME", t.TempDir())
	session, _, err := CreateSession("attributed", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(SessionPath(session.ID), "repo", "src")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	claude := &AgentIdentity{Harness: "claude-code", Session: "claude-1"}
	codex := &AgentIdentity{Harness: "codex", Session: "thread-1"}
	for _, agent := range []*AgentIdentity{claude, claude, codex, nil} {
		if err := RecordAgentPresence(nested, agent); err != nil {
			t.Fatal(err)
		}
	}
	if err := RecordAgentPresence(t.TempDir(), codex); err != nil {
		t.Fatalf("outside an environment: %v", err)
	}
	events, err := ReadEvents(session.ID, time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	var recorded []AgentIdentity
	for _, event := range events {
		if event.Type == "agent.session" {
			recorded = append(recorded, *event.Agent)
		}
	}
	if len(recorded) != 2 || recorded[0] != *codex || recorded[1] != *claude {
		t.Fatalf("agent.session events = %+v", recorded)
	}
}

func TestRecordAgentPresenceSkipsAgentsAlreadyInTheLog(t *testing.T) {
	t.Setenv("XWING_HOME", t.TempDir())
	session, _, err := CreateSession("mutated", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_THREAD_ID", "thread-1")
	if _, err := RecordEvent(session.ID, "environment.renamed", "", nil); err != nil {
		t.Fatal(err)
	}
	if err := RecordAgentPresence(SessionPath(session.ID), &AgentIdentity{Harness: "codex", Session: "thread-1"}); err != nil {
		t.Fatal(err)
	}
	events, err := ReadEvents(session.ID, time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if event.Type == "agent.session" {
			t.Fatalf("events = %+v", events)
		}
	}
}

func TestAgentSessionsOrdersByLastSeen(t *testing.T) {
	t.Setenv("XWING_HOME", t.TempDir())
	id := "agent-sessions"
	sessions, err := AgentSessions(id)
	if err != nil || sessions == nil || len(sessions) != 0 {
		t.Fatalf("missing log: sessions=%+v err=%v", sessions, err)
	}
	if err := EnsureGeneratedState(id); err != nil {
		t.Fatal(err)
	}
	lines := "" +
		`{"id":"a","at":"2026-01-01T00:00:01Z","type":"agent.session","agent":{"harness":"claude-code","session":"c1"}}` + "\n" +
		`{"id":"b","at":"2026-01-01T00:00:02Z","type":"agent.session","agent":{"harness":"codex","session":"t1"}}` + "\n" +
		`{"id":"c","at":"2026-01-01T00:00:03.6Z","type":"environment.renamed","agent":{"harness":"claude-code","session":"c1"}}` + "\n" +
		`{"id":"d","at":"2026-01-01T00:00:03.677178Z","type":"environment.refreshed"}` + "\n" +
		`{"id":"e","at":"2026-01-01T00:00:03.677178Z","type":"agent.session","agent":{"harness":"cursor"}}` + "\n"
	if err := os.WriteFile(EventsPath(id), []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	sessions, err = AgentSessions(id)
	if err != nil {
		t.Fatal(err)
	}
	want := []AgentSession{
		{Harness: "cursor", FirstSeen: "2026-01-01T00:00:03.677178Z", LastSeen: "2026-01-01T00:00:03.677178Z"},
		{Harness: "claude-code", Session: "c1", FirstSeen: "2026-01-01T00:00:01Z", LastSeen: "2026-01-01T00:00:03.6Z"},
		{Harness: "codex", Session: "t1", FirstSeen: "2026-01-01T00:00:02Z", LastSeen: "2026-01-01T00:00:02Z"},
	}
	if len(sessions) != len(want) {
		t.Fatalf("sessions = %+v", sessions)
	}
	for i := range want {
		if sessions[i] != want[i] {
			t.Fatalf("sessions = %+v, want %+v", sessions, want)
		}
	}
}

func TestRecordAgentPresenceCoversArchivedEnvironments(t *testing.T) {
	t.Setenv("XWING_HOME", t.TempDir())
	session, _, err := CreateSession("retained", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	archived, err := ArchiveSession(session.ID)
	if err != nil {
		t.Fatal(err)
	}
	agent := &AgentIdentity{Harness: "codex", Session: "thread-1"}
	for range 2 {
		if err := RecordAgentPresence(SessionStoragePath(archived), agent); err != nil {
			t.Fatal(err)
		}
	}
	sessions, err := AgentSessions(session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 || sessions[0].Session != "thread-1" {
		t.Fatalf("agent sessions = %+v", sessions)
	}
	if _, err := FindSession("id:" + session.ID); err == nil {
		t.Fatal("recording presence reactivated the archived environment")
	}
}
