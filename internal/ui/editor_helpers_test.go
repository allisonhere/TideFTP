package ui

import (
	"testing"

	"tideftp/internal/session"
)

// openEditor opens the connection editor on target and lets its password
// lookup finish. A target without an ID is a new, unsaved connection.
func openEditor(t *testing.T, model Model, target session.Target) Model {
	t.Helper()
	cmd := model.openConnectFormFor(target, connectFieldName)
	return settle(t, model, cmd)
}
