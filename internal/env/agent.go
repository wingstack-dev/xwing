package env

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

const agentSessionEvent = "agent.session"

// agentActivityEvent marks an agent running xwing from inside an active
// environment. Unlike agent.session presence it counts toward LastActivity, so
// an agent working in an environment keeps it from being archived.
const agentActivityEvent = "agent.activity"

// agentActivityInterval bounds how often agent.activity is appended; it is far
// shorter than AutoArchiveAfter, so throttling never lets a working
// environment come due.
const agentActivityInterval = time.Hour

var agentVariables = []string{
	"XWING_AGENT_HARNESS",
	"XWING_AGENT_SESSION",
	"CLAUDE_CODE_SESSION_ID",
	"CODEX_THREAD_ID",
	"CODEX_SESSION_ID",
	"AI_AGENT",
	"AI_AGENT_SESSION_ID",
}

// AgentIdentity names the AI agent session running xwing: its harness and,
// when the harness exposes one, a resumable session ID.
type AgentIdentity struct {
	Harness string `json:"harness"`
	Session string `json:"session,omitempty"`
}

// AgentSession summarizes one agent session's activity in an environment.
// FirstSeen and LastSeen are event timestamps in RFC3339.
type AgentSession struct {
	Harness   string `json:"harness"`
	Session   string `json:"session,omitempty"`
	FirstSeen string `json:"first_seen"`
	LastSeen  string `json:"last_seen"`
}

// DetectAgent reports the agent session described by getenv, usually
// os.Getenv, or nil when xwing is not running under a known agent. Explicit
// XWING_AGENT_HARNESS (+ optional XWING_AGENT_SESSION) takes precedence so
// harness-agnostic orchestrators can attribute sessions directly; otherwise
// Claude Code, Codex, and AI_AGENT (+ optional AI_AGENT_SESSION_ID) are read.
func DetectAgent(getenv func(string) string) *AgentIdentity {
	value := func(name string) string { return strings.TrimSpace(getenv(name)) }
	if harness := value("XWING_AGENT_HARNESS"); harness != "" {
		return &AgentIdentity{Harness: harness, Session: value("XWING_AGENT_SESSION")}
	}
	if session := value("CLAUDE_CODE_SESSION_ID"); session != "" {
		return &AgentIdentity{Harness: "claude-code", Session: session}
	}
	for _, name := range []string{"CODEX_THREAD_ID", "CODEX_SESSION_ID"} {
		if session := value(name); session != "" {
			return &AgentIdentity{Harness: "codex", Session: session}
		}
	}
	if harness := value("AI_AGENT"); harness != "" {
		return &AgentIdentity{Harness: harness, Session: value("AI_AGENT_SESSION_ID")}
	}
	return nil
}

// ForgetAgent removes agent identity from this process's environment, so
// events it or its children record are not attributed to an agent session.
func ForgetAgent() {
	for _, name := range agentVariables {
		_ = os.Unsetenv(name)
	}
}

// RecordAgentPresence appends an agent.session event to the active or
// archived environment enclosing dir unless an event there already carries the
// same agent, so an agent that only reads an environment still leaves a trace.
// Directories outside the environment and archive roots return nil without
// listing sessions.
func RecordAgentPresence(dir string, agent *AgentIdentity) error {
	if agent == nil {
		return nil
	}
	for _, root := range []string{SessionsRoot(), filepath.Join(Home(), "sessions")} {
		if pathInside(dir, root) {
			if s, err := SessionForPath(dir); err == nil {
				return recordAgentPresence(s.ID, agent)
			}
			rel, err := filepath.Rel(canonicalPath(root), canonicalPath(dir))
			if err != nil || rel == "." {
				return err
			}
			s, err := loadSessionAt(filepath.Join(root, strings.Split(rel, string(filepath.Separator))[0]))
			if err != nil {
				return err
			}
			return recordAgentPresence(s.ID, agent)
		}
	}
	return nil
}

// RecordAgentWork is RecordAgentPresence for an agent whose working directory
// is dir. Inside an active environment it also stamps activity, at most once per
// agentActivityInterval and only when nothing else was recorded in that window,
// because an agent sitting in an environment is using it.
func RecordAgentWork(dir string, agent *AgentIdentity, now time.Time) error {
	if agent == nil {
		return nil
	}
	for _, root := range []string{SessionsRoot(), filepath.Join(Home(), "sessions")} {
		if pathInside(dir, root) {
			s, err := SessionForPath(dir)
			if err != nil {
				return RecordAgentPresence(dir, agent)
			}
			if err := recordAgentPresence(s.ID, agent); err != nil {
				return err
			}
			return stampAgentActivity(s.ID, agent, now)
		}
	}
	return RecordAgentPresence(dir, agent)
}

func stampAgentActivity(id string, agent *AgentIdentity, now time.Time) error {
	release, err := lockEventLog(id)
	if err != nil {
		return err
	}
	defer release()
	recent, err := ReadEvents(id, now.Add(-agentActivityInterval), 0)
	if err != nil {
		return err
	}
	for _, event := range recent {
		if event.Type != agentSessionEvent {
			return nil
		}
	}
	event, err := newEvent(agentActivityEvent, "", nil, agent)
	if err != nil {
		return err
	}
	return appendEvent(id, event)
}

func recordAgentPresence(id string, agent *AgentIdentity) error {
	if agent == nil {
		return nil
	}
	event, err := newEvent(agentSessionEvent, "", nil, agent)
	if err != nil {
		return err
	}
	release, err := lockEventLog(id)
	if err != nil {
		return err
	}
	defer release()
	events, err := ReadEvents(id, time.Time{}, 0)
	if err != nil {
		return err
	}
	for _, existing := range events {
		if existing.Agent != nil && *existing.Agent == *agent {
			return nil
		}
	}
	return appendEvent(id, event)
}

// AgentSessions lists the agent sessions recorded in an environment's event
// log, most recently seen first. An environment without a log has none.
//
//	sessions, err := env.AgentSessions(s.ID)
func AgentSessions(id string) ([]AgentSession, error) {
	events, err := ReadEvents(id, time.Time{}, 0)
	if err != nil {
		return nil, err
	}
	sessions := []AgentSession{}
	index := map[AgentIdentity]int{}
	for _, event := range events {
		if event.Agent == nil {
			continue
		}
		if i, ok := index[*event.Agent]; ok {
			sessions[i].FirstSeen = event.At
			continue
		}
		index[*event.Agent] = len(sessions)
		sessions = append(sessions, AgentSession{Harness: event.Agent.Harness, Session: event.Agent.Session, FirstSeen: event.At, LastSeen: event.At})
	}
	return sessions, nil
}
