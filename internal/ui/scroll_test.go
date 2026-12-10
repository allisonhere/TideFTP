package ui

import (
	"fmt"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"tideftp/internal/domain"
)

// longLocalModel is a model whose local pane holds far more rows than fit.
func longLocalModel(t *testing.T, rows int) Model {
	t.Helper()
	model := loadedModel(t, newScriptedEngine())
	model.width, model.height = 120, 36
	model.focus = focusLocal
	entries := make([]domain.Entry, rows)
	for i := range entries {
		entries[i] = domain.Entry{Name: fmt.Sprintf("file-%03d", i)}
	}
	model.local.entries, model.local.allEntries = entries, entries
	model.local.cursor, model.local.offset = 0, 0
	return model
}

func wheel(model Model, button tea.MouseButton, y int) Model {
	next, _ := model.updateMouse(tea.MouseMsg{Action: tea.MouseActionPress, Button: button, X: 5, Y: y})
	return next.(Model)
}

func TestWheelScrollsThePaneUnderThePointer(t *testing.T) {
	model := longLocalModel(t, 500)
	visible := model.filePaneVisibleRows()

	model = wheel(model, tea.MouseButtonWheelDown, firstFileRow+2)
	if model.local.offset != wheelScrollRows {
		t.Fatalf("offset after one notch down = %d, want %d", model.local.offset, wheelScrollRows)
	}
	// The cursor was scrolled off the top, so it follows to the first row.
	if model.local.cursor != model.local.offset {
		t.Fatalf("cursor = %d, want it pulled to the window's top row %d", model.local.cursor, model.local.offset)
	}
	model.local.cursor = model.local.offset + 5
	before := model.local.cursor
	model = wheel(model, tea.MouseButtonWheelDown, firstFileRow)
	if model.local.cursor != before {
		t.Fatalf("a cursor still on screen moved from %d to %d", before, model.local.cursor)
	}

	model = wheel(model, tea.MouseButtonWheelUp, firstFileRow)
	model = wheel(model, tea.MouseButtonWheelUp, firstFileRow)
	model = wheel(model, tea.MouseButtonWheelUp, firstFileRow)
	if model.local.offset != 0 {
		t.Fatalf("scrolling back up left offset %d, want 0", model.local.offset)
	}

	for range 400 {
		model = wheel(model, tea.MouseButtonWheelDown, firstFileRow)
	}
	if want := 500 - visible; model.local.offset != want {
		t.Fatalf("offset after scrolling past the end = %d, want clamped to %d", model.local.offset, want)
	}
	if model.local.cursor != model.local.offset {
		t.Fatalf("cursor at the end = %d, want the window top %d", model.local.cursor, model.local.offset)
	}
}

func TestOnlyLeftClickMovesCursor(t *testing.T) {
	model := longLocalModel(t, 20)
	for _, button := range []tea.MouseButton{tea.MouseButtonRight, tea.MouseButtonMiddle} {
		next, _ := model.updateMouse(tea.MouseMsg{Action: tea.MouseActionPress, Button: button, X: 5, Y: firstFileRow + 4})
		if got := next.(Model).local.cursor; got != 0 {
			t.Fatalf("button %v moved the cursor to %d", button, got)
		}
	}
}

func TestJumpAndPageKeys(t *testing.T) {
	model := longLocalModel(t, 500)
	visible := model.filePaneVisibleRows()

	model = press(t, model, runes("G"))
	if model.local.cursor != 499 {
		t.Fatalf("G -> cursor %d, want 499", model.local.cursor)
	}
	model = press(t, model, runes("g"))
	if model.local.cursor != 0 || model.local.offset != 0 {
		t.Fatalf("g -> cursor %d offset %d, want 0/0", model.local.cursor, model.local.offset)
	}
	model = press(t, model, tea.KeyMsg{Type: tea.KeyEnd})
	if model.local.cursor != 499 {
		t.Fatalf("end -> cursor %d, want 499", model.local.cursor)
	}
	model = press(t, model, tea.KeyMsg{Type: tea.KeyHome})
	if model.local.cursor != 0 {
		t.Fatalf("home -> cursor %d, want 0", model.local.cursor)
	}

	model = press(t, model, tea.KeyMsg{Type: tea.KeyPgDown})
	if model.local.cursor != visible {
		t.Fatalf("pgdown -> cursor %d, want a full page (%d)", model.local.cursor, visible)
	}
	model = press(t, model, tea.KeyMsg{Type: tea.KeyCtrlD})
	if want := visible + visible/2; model.local.cursor != want {
		t.Fatalf("ctrl+d -> cursor %d, want %d", model.local.cursor, want)
	}
	model = press(t, model, tea.KeyMsg{Type: tea.KeyCtrlU})
	if model.local.cursor != visible {
		t.Fatalf("ctrl+u -> cursor %d, want %d", model.local.cursor, visible)
	}
}
