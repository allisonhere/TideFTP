package ui

import (
	"errors"
	"fmt"

	tea "github.com/charmbracelet/bubbletea"

	"tideftp/internal/domain"
	"tideftp/internal/notify"
)

// notifyDoneMsg is the result of handing a notification to the OS.
type notifyDoneMsg struct{ err error }

// queueSettled reports whether the queue has truly finished: nothing waiting
// or running, no folder scan still feeding it, and no checksum still being
// computed (a mismatch demotes a finished row to Failed, so the verdict is not
// in until then).
func (m Model) queueSettled() bool {
	if m.queueBusy() || m.scanCancel != nil {
		return false
	}
	for _, t := range m.transfers {
		if t.Status == domain.Done && t.Message == verifyingMessage {
			return false
		}
	}
	return true
}

// queueSummary describes the batch that just drained. ok is false when it
// holds nothing worth announcing: a batch the user canceled outright was
// watched by them, so it stays silent.
func (m Model) queueSummary() (title, body string, ok bool) {
	var done, failed int
	var bytes int64
	for _, t := range m.transfers {
		if m.queueBatchActive && t.ID < m.queueBatchStartID {
			continue
		}
		switch t.Status {
		case domain.Done:
			done++
			bytes += max(t.BytesTotal, t.BytesDone)
		case domain.Failed:
			failed++
		}
	}
	if done+failed == 0 {
		return "", "", false
	}
	title = "Transfers complete"
	if failed > 0 {
		title = "Transfers finished with errors"
	}
	switch {
	case done == 0:
		body = fmt.Sprintf("%d failed", failed)
	case done == 1:
		body = "1 file · " + formatSize(bytes)
	default:
		body = fmt.Sprintf("%d files · %s", done, formatSize(bytes))
	}
	if failed > 0 && done > 0 {
		body += fmt.Sprintf(" · %d failed", failed)
	}
	return title, body, true
}

// queueNotification returns the command that announces a drained queue, or
// nil. notifyPending is armed by a finished transfer and consumed here, so one
// batch announces itself once even though both the last transfer event and
// the last checksum result get to ask.
func (m *Model) queueNotification() tea.Cmd {
	if !m.notifyOnComplete || !m.notifyPending || !m.queueSettled() {
		return nil
	}
	m.notifyPending = false
	title, body, ok := m.queueSummary()
	if !ok {
		return nil
	}
	send := m.notifier
	return func() tea.Msg { return notifyDoneMsg{err: send(title, body)} }
}

// applyNotifyDone logs a notification that could not be delivered. It is
// only logged: the user is, by definition, not looking at the screen.
func (m *Model) applyNotifyDone(msg notifyDoneMsg) {
	switch {
	case msg.err == nil:
	case errors.Is(msg.err, notify.ErrUnavailable):
		m.appendLog("notification not sent: " + msg.err.Error() + " (install notify-send on Linux)")
	default:
		m.appendLog("notification failed: " + msg.err.Error())
	}
}
