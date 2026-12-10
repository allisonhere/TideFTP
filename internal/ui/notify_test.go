package ui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"tideftp/internal/config"
	"tideftp/internal/domain"
	"tideftp/internal/fakefs"
	"tideftp/internal/notify"
	"tideftp/internal/transfer"
)

type sentNotification struct{ title, body string }

// notifyModel is a connected model with notifications on, a recorder in place
// of the OS, and two running transfers (ids 1 and 2) of 1 KiB each.
func notifyModel(t *testing.T, sent *[]sentNotification) Model {
	t.Helper()
	model, _ := loadedModelWithDialer(t, &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()})
	model.notifyOnComplete = true
	model.notifier = func(title, body string) error {
		*sent = append(*sent, sentNotification{title, body})
		return nil
	}
	model.transfers = []domain.Transfer{
		{ID: 1, Status: domain.Active, BytesTotal: 1024},
		{ID: 2, Status: domain.Active, BytesTotal: 1024},
	}
	model.queueBatchStartID, model.queueBatchActive = 1, true
	return model
}

// finish feeds a terminal event for transfer id and runs whatever command the
// model returns, the way the program loop would.
func finish(t *testing.T, model Model, id int, kind transfer.EventKind) Model {
	t.Helper()
	updated, cmd := model.Update(transfer.Event{ID: id, Kind: kind})
	return settle(t, updated.(Model), cmd)
}

func TestNotifiesOnceWhenTheQueueDrains(t *testing.T) {
	var sent []sentNotification
	model := notifyModel(t, &sent)

	model = finish(t, model, 1, transfer.Completed)
	if len(sent) != 0 {
		t.Fatalf("notified with transfer 2 still running: %+v", sent)
	}
	model = finish(t, model, 2, transfer.Completed)
	if len(sent) != 1 || sent[0].title != "Transfers complete" || sent[0].body != "2 files · 2.0 KB" {
		t.Fatalf("notifications = %+v, want one \"Transfers complete\" / \"2 files · 2.0 KB\"", sent)
	}
	if model.notifyPending {
		t.Fatalf("notifyPending left armed after announcing")
	}
}

func TestNotificationReportsFailures(t *testing.T) {
	var sent []sentNotification
	model := notifyModel(t, &sent)

	model = finish(t, model, 1, transfer.Completed)
	_ = finish(t, model, 2, transfer.Failed)
	if len(sent) != 1 || sent[0].title != "Transfers finished with errors" || !strings.HasSuffix(sent[0].body, "· 1 failed") {
		t.Fatalf("notifications = %+v, want an errors notification ending \"· 1 failed\"", sent)
	}
}

func TestNoNotificationWhenOffOrCanceled(t *testing.T) {
	var sent []sentNotification
	model := notifyModel(t, &sent)
	model.notifyOnComplete = false
	model = finish(t, model, 1, transfer.Completed)
	_ = finish(t, model, 2, transfer.Completed)
	if len(sent) != 0 {
		t.Fatalf("notified with the setting off: %+v", sent)
	}

	model = notifyModel(t, &sent)
	model = finish(t, model, 1, transfer.Canceled)
	_ = finish(t, model, 2, transfer.Canceled)
	if len(sent) != 0 {
		t.Fatalf("notified for a batch the user canceled: %+v", sent)
	}
}

func TestNotificationWaitsForChecksumVerification(t *testing.T) {
	var sent []sentNotification
	model := notifyModel(t, &sent)
	model.transfers = model.transfers[:1]
	model.verifyChecksums = true

	updated, _ := model.Update(transfer.Event{ID: 1, Kind: transfer.Completed})
	model = updated.(Model)
	if len(sent) != 0 || model.transfers[0].Message != verifyingMessage {
		t.Fatalf("sent %+v with the checksum still running (row %q)", sent, model.transfers[0].Message)
	}

	// A mismatch turns the finished row into a failure, and the notification
	// has to say so.
	updated, cmd := model.Update(verifyDoneMsg{id: 1, match: false})
	_ = settle(t, updated.(Model), cmd)
	if len(sent) != 1 || sent[0].title != "Transfers finished with errors" {
		t.Fatalf("notifications = %+v, want one errors notification after the mismatch", sent)
	}
}

func TestNotificationFailureIsLoggedNotShown(t *testing.T) {
	model, _ := loadedModelWithDialer(t, &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()})
	updated, _ := model.Update(notifyDoneMsg{err: notify.ErrUnavailable})
	got := updated.(Model)
	if last := got.logs[len(got.logs)-1]; !strings.Contains(last, "notify-send") {
		t.Fatalf("last log line = %q, want a hint about notify-send", last)
	}
	if got.statusErr {
		t.Fatalf("a failed notification raised a status error")
	}
	updated, _ = got.Update(notifyDoneMsg{err: errors.New("boom")})
	if last := updated.(Model).logs[len(updated.(Model).logs)-1]; !strings.Contains(last, "boom") {
		t.Fatalf("last log line = %q, want the error", last)
	}
}

func TestNotifySettingTogglesAndPersists(t *testing.T) {
	model, _ := loadedModelWithDialer(t, &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()})
	var saved bool
	model.save = func(c config.Config) error { saved = c.NotifyOnComplete; return nil }
	model.overlay, model.settingsDetail = overlaySettings, true
	for i, f := range model.settingsVisibleFields() {
		if f == settingsFieldNotify {
			model.settingsCursor = i
		}
	}

	model = press(t, model, tea.KeyMsg{Type: tea.KeyRight})
	if !model.notifyOnComplete || !saved {
		t.Fatalf("notifyOnComplete = %v, saved = %v; want both on after toggling", model.notifyOnComplete, saved)
	}
	model = press(t, model, tea.KeyMsg{Type: tea.KeyRight})
	if model.notifyOnComplete || saved {
		t.Fatalf("notifyOnComplete = %v, saved = %v; want both off after toggling back", model.notifyOnComplete, saved)
	}
}
