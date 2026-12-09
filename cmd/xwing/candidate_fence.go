package main

import (
	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/toolruntime"
)

type candidateFencePending struct {
	Session   int    `json:"session,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	Tool      string `json:"tool,omitempty"`
	Reason    string `json:"reason"`
}
type candidateFenceSummary struct {
	Inspected      int                     `json:"inspected"`
	Fenced         int                     `json:"fenced"`
	PendingCount   int                     `json:"pending_count"`
	Pending        []candidateFencePending `json:"pending,omitempty"`
	PendingOmitted int                     `json:"pending_omitted,omitempty"`
}

func (r *candidateFenceSummary) pending(s env.Session, tool, reason string) {
	r.PendingCount++
	if len(r.Pending) < 10 {
		r.Pending = append(r.Pending, candidateFencePending{Session: s.Number, SessionID: s.ID, Tool: tool, Reason: reason})
	} else {
		r.PendingOmitted++
	}
}

func fenceCandidateManagers() candidateFenceSummary {
	result := candidateFenceSummary{}
	sessions, err := env.InspectSessions()
	if err != nil {
		result.pending(env.Session{}, "", "session_catalog_unverified")
		return result
	}
	store, err := candidateStore()
	if err != nil {
		result.pending(env.Session{}, "", "current_manager_unavailable")
		return result
	}
	known := map[string]bool{}
	for _, s := range sessions {
		known[s.ID] = true
	}
	recorded, e := store.RecordedSessions()
	if e != nil {
		result.pending(env.Session{}, "", "candidate_catalog_unverified")
	} else {
		for _, id := range recorded {
			if !known[id] {
				result.pending(env.Session{ID: id}, "", "session_unresolved")
			}
		}
	}
	for _, s := range sessions {
		release, err := store.ReadLock(candidateSession(s))
		if err != nil {
			result.pending(s, "", "session_busy")
			continue
		}
		records, err := store.List(candidateSession(s), false)
		release()
		if err != nil {
			result.pending(s, "", "candidate_catalog_unverified")
			continue
		}
		needed := false
		for _, r := range records {
			needed = needed || r.FormatVersion == 1 || r.PendingInstall != nil
		}
		if !needed {
			continue
		}
		unlock, err := store.Lock(candidateSession(s), true)
		if err != nil {
			result.pending(s, "", "session_busy")
			continue
		}
		func() {
			defer unlock()
			current, e := env.InspectSession("id:" + s.ID)
			if e != nil {
				result.pending(s, "", "session_membership_changed")
				return
			}
			records, e = store.List(candidateSession(current), false)
			if e != nil {
				result.pending(s, "", "candidate_catalog_unverified")
				return
			}
			for _, r := range records {
				if r.PendingInstall != nil {
					result.pending(s, r.Tool, "installer_cleanup_pending")
					continue
				}
				if r.FormatVersion != 1 {
					continue
				}
				result.Inspected++
				if r.Binary == "" {
					result.pending(s, r.Tool, "candidate_not_published")
					continue
				}
				if r.Profile != "build-only" {
					if e = toolruntime.Stop(runtimeSpec(current, r)); e != nil {
						result.pending(s, r.Tool, "runtime_not_verified_inactive")
						continue
					}
				}
				if _, changed, e := store.Fence(candidateSession(current), r.Tool); e != nil {
					result.pending(s, r.Tool, "launcher_ownership_unverified")
				} else if changed {
					result.Fenced++
				}
			}
		}()
	}
	return result
}
