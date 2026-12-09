package env

// InspectSessions reads persisted active sessions without migration or index writes.
func InspectSessions() ([]Session, error) { return loadSessions() }

// InspectAllSessions reads persisted active and archived environments in one
// pass without migration or index writes.
func InspectAllSessions() (active, archived []Session, err error) {
	active, archived, unreadable, err := scanEnvRoots()
	if err == nil {
		err = firstManifestError(unreadable)
	}
	if err != nil {
		return nil, nil, err
	}
	return active, archived, nil
}

// InspectSessionStatus reads live repository state without changing the session.
func InspectSessionStatus(ref string) (Session, error) {
	s, err := InspectSession(ref)
	if err != nil {
		return Session{}, err
	}
	inspectSessionWorktrees(&s)
	return s, nil
}
