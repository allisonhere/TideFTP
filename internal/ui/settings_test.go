package ui

import (
	"strings"
	"testing"

	"github.com/allisonhere/tideui"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"tideftp/internal/config"
	"tideftp/internal/fakefs"
	"tideftp/internal/localfs"
	"tideftp/internal/session"
)

// openSettingsAt opens the overlay and walks to field with the real keys:
// down through the sections, right into the rows, down to the row.
func openSettingsAt(t *testing.T, model Model, field settingsField) Model {
	t.Helper()
	model = press(t, model, runes(","))
	for range len(settingsSectionNames) {
		if model.settingsSection() == settingsSectionOf(field) {
			break
		}
		model = press(t, model, tea.KeyMsg{Type: tea.KeyDown})
	}
	model = press(t, model, tea.KeyMsg{Type: tea.KeyRight})
	for range int(settingsFieldCount) {
		if model.settingsFieldAt(model.settingsCursor) == field {
			return model
		}
		model = press(t, model, tea.KeyMsg{Type: tea.KeyDown})
	}
	t.Fatalf("could not reach settings row %v", field)
	return model
}

func TestSettingsOverlayOpensAndCloses(t *testing.T) {
	model := loadedModel(t, newScriptedEngine())

	model = press(t, model, runes(","))
	if model.overlay != overlaySettings {
		t.Fatalf("overlay = %v, want overlaySettings", model.overlay)
	}
	if model.settingsCursor != 0 {
		t.Fatalf("settingsCursor = %d, want 0 on open", model.settingsCursor)
	}

	model = press(t, model, tea.KeyMsg{Type: tea.KeyEsc})
	if model.overlay != overlayNone {
		t.Fatalf("esc did not close the settings overlay, overlay = %v", model.overlay)
	}
}

func TestSettingsNavigationWrapsInsideEachPane(t *testing.T) {
	model := loadedModel(t, newScriptedEngine())
	model = press(t, model, runes(","))

	// The sections pane has focus on open: up from the first section wraps
	// to the last, and lands on that section's first row.
	model = press(t, model, tea.KeyMsg{Type: tea.KeyUp})
	if got := model.settingsSection(); got != len(settingsSectionNames)-1 {
		t.Fatalf("section after up from the first = %d, want the last (%d)", got, len(settingsSectionNames)-1)
	}
	model = press(t, model, tea.KeyMsg{Type: tea.KeyDown})
	if model.settingsSection() != 0 || model.settingsCursor != 0 {
		t.Fatalf("section/cursor after down from the last = %d/%d, want 0/0 (wrapped)", model.settingsSection(), model.settingsCursor)
	}

	// Inside a section, rows wrap within it and never spill into the next.
	model = press(t, model, tea.KeyMsg{Type: tea.KeyRight})
	if !model.settingsDetail {
		t.Fatalf("right did not move focus to the rows pane")
	}
	model = press(t, model, tea.KeyMsg{Type: tea.KeyUp})
	if got := model.settingsFieldAt(model.settingsCursor); got != settingsFieldPillEnds {
		t.Fatalf("row after up from the first Display row = %v, want Pill ends (wrapped inside the section)", got)
	}
	model = press(t, model, tea.KeyMsg{Type: tea.KeyEsc})
	if model.settingsDetail || model.overlay != overlaySettings {
		t.Fatalf("esc in the rows pane should step back to the sections, not close (detail=%v overlay=%v)", model.settingsDetail, model.overlay)
	}
}

func TestSettingsTogglesShadowAndIconsAndPersists(t *testing.T) {
	var saved []config.Config
	save := func(c config.Config) error { saved = append(saved, c); return nil }
	cfg := config.Default()
	cfg.Shadow = true
	cfg.ShowIcons = true
	dialer := &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()}
	model := NewModel(localfs.New(), dialer, []session.Target{testTarget}, cfg, save, nil, "")
	model.width, model.height = 120, 36

	model = openSettingsAt(t, model, settingsFieldShadow)
	model = press(t, model, runes("-"))
	if model.shadow {
		t.Fatalf("shadow = true after toggling, want false")
	}

	for model.settingsCursor != int(settingsFieldIcons) {
		model = press(t, model, tea.KeyMsg{Type: tea.KeyDown})
	}
	model = press(t, model, tea.KeyMsg{Type: tea.KeyEnter})
	if model.showIcons {
		t.Fatalf("showIcons = true after toggling, want false")
	}

	if len(saved) < 2 {
		t.Fatalf("toggling settings rows should persist each change, saved = %d times", len(saved))
	}
	last := saved[len(saved)-1]
	if last.Shadow || last.ShowIcons {
		t.Fatalf("persisted config = %+v, want both Shadow and ShowIcons false", last)
	}
}

func TestSettingsCyclesDensity(t *testing.T) {
	model := loadedModel(t, newScriptedEngine())
	if model.density != tideui.Compact {
		t.Fatalf("default density = %v, want Compact", model.density)
	}

	model = openSettingsAt(t, model, settingsFieldDensity)
	model = press(t, model, tea.KeyMsg{Type: tea.KeyRight})

	if model.density != tideui.Comfortable {
		t.Fatalf("density after cycling = %v, want Comfortable", model.density)
	}
}

func TestSettingsSeparatesInterruptedTransferRecoveryFromReconnect(t *testing.T) {
	model := loadedModel(t, newScriptedEngine())
	model = openSettingsAt(t, model, settingsFieldRecoverInterrupted)
	model = press(t, model, tea.KeyMsg{Type: tea.KeyEnter})
	if model.recoverInterruptedTransfers {
		t.Fatal("Recover interrupted remained on after toggling")
	}
	if !model.autoReconnect {
		t.Fatal("turning off recovery should not disable reconnecting")
	}
	if model.snapshotConfig().RecoverInterruptedTransfers {
		t.Fatal("recovery preference was not persisted in the config snapshot")
	}
}

func TestSettingsConnectivityCheckTogglesAndReleasesAPause(t *testing.T) {
	model := loadedModel(t, newScriptedEngine())
	model.connectivity = connectivityState{phase: connectivityPaused}
	model.transferFailureStreak = 2

	model = openSettingsAt(t, model, settingsFieldCheckConnectivity)
	model = press(t, model, tea.KeyMsg{Type: tea.KeyEnter})

	if model.checkConnectivity {
		t.Fatal("Connectivity check remained on after toggling")
	}
	if model.snapshotConfig().CheckConnectivity {
		t.Fatal("connectivity preference was not persisted in the config snapshot")
	}
	if model.connectivity.phase != connectivityIdle || model.transferFailureStreak != 0 {
		t.Fatal("turning the check off did not release the paused queue")
	}
}

func TestSettingsMaxParallelRespectsDirectionAndClamps(t *testing.T) {
	model := loadedModel(t, newScriptedEngine())
	model.maxParallel = 1
	model = openSettingsAt(t, model, settingsFieldMaxParallel)

	model = press(t, model, runes("-"))
	if model.maxParallel != 1 {
		t.Fatalf("maxParallel after - at the floor = %d, want clamped to 1", model.maxParallel)
	}

	model = press(t, model, tea.KeyMsg{Type: tea.KeyRight})
	if model.maxParallel != 2 {
		t.Fatalf("maxParallel after + = %d, want 2", model.maxParallel)
	}
}

func TestSettingsEditorCyclesAndPersists(t *testing.T) {
	var saved []config.Config
	save := func(c config.Config) error { saved = append(saved, c); return nil }
	dialer := &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()}
	model := NewModel(localfs.New(), dialer, []session.Target{testTarget}, config.Default(), save, nil, "")
	model.width, model.height = 120, 36

	model = openSettingsAt(t, model, settingsFieldEditor)

	choices := editorChoices()
	if len(choices) < 2 {
		t.Skip("no editors on PATH to cycle to")
	}

	model = press(t, model, tea.KeyMsg{Type: tea.KeyRight})
	if model.editorSetting != choices[1] {
		t.Fatalf("editorSetting after one cycle = %q, want %q", model.editorSetting, choices[1])
	}
	if len(saved) == 0 || saved[len(saved)-1].Editor != choices[1] {
		t.Fatalf("cycling the Editor row did not persist: saved = %+v", saved)
	}

	model = press(t, model, runes("-"))
	if model.editorSetting != "" {
		t.Fatalf("editorSetting after cycling back = %q, want \"\" (auto)", model.editorSetting)
	}
}

func TestSettingsThemeCyclesLiveWithoutLeavingSettings(t *testing.T) {
	model := loadedModel(t, newScriptedEngine())
	themes := appThemes()
	if len(themes) < 2 {
		t.Fatalf("need at least 2 themes to test cycling, got %d", len(themes))
	}
	model = openSettingsAt(t, model, settingsFieldTheme)
	start := model.theme.Name

	model = press(t, model, tea.KeyMsg{Type: tea.KeyRight})

	if model.overlay != overlaySettings {
		t.Fatalf("overlay after cycling the theme = %v, want to stay in overlaySettings", model.overlay)
	}
	if model.theme.Name == start {
		t.Fatalf("theme did not change after cycling right")
	}
	if model.theme.Name != themes[1].Name {
		t.Fatalf("theme after one right = %q, want %q (the next entry in appThemes)", model.theme.Name, themes[1].Name)
	}

	model = press(t, model, runes("-"))
	if model.theme.Name != start {
		t.Fatalf("theme after cycling back left = %q, want the original %q", model.theme.Name, start)
	}

	// Stepping back from the first theme wraps to the last.
	model = press(t, model, runes("-"))
	if model.theme.Name != themes[len(themes)-1].Name {
		t.Fatalf("theme after wrapping left = %q, want the last entry %q", model.theme.Name, themes[len(themes)-1].Name)
	}
}

func TestSettingsThemeRowOpensThePicker(t *testing.T) {
	model := loadedModel(t, newScriptedEngine())
	model = openSettingsAt(t, model, settingsFieldTheme)

	updated, _ := model.updateKey(tea.KeyMsg{Type: tea.KeyEnter})
	model = updated.(Model)

	if model.overlay != overlayTheme {
		t.Fatalf("overlay after activating Theme = %v, want overlayTheme", model.overlay)
	}
}

func TestSettingsOverlayRendersEveryRow(t *testing.T) {
	model, _ := loadedModelWithDialer(t, &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()})
	model = press(t, model, runes(","))

	plain := ansi.Strip(model.View())
	for _, want := range []string{"settings", "DISPLAY", "Transfers", "Connection", "General", "Updates", "Theme", "Density", "Shadow", "Icons", "Pill ends"} {
		if !strings.Contains(plain, want) {
			t.Errorf("settings overlay is missing %q", want)
		}
	}
}

// Pill ends default to square, which needs no special font; round is a choice
// the setting remembers.
func TestSettingsPillEndsDefaultToSquareAndPersist(t *testing.T) {
	var saved []config.Config
	save := func(c config.Config) error { saved = append(saved, c); return nil }
	dialer := &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()}
	model := NewModel(localfs.New(), dialer, []session.Target{testTarget}, config.Default(), save, nil, "")
	model.width, model.height = 120, 36
	if model.pillRound {
		t.Fatalf("pills must be square by default")
	}

	model = openSettingsAt(t, model, settingsFieldPillEnds)
	model = press(t, model, tea.KeyMsg{Type: tea.KeyRight})
	if !model.pillRound || model.settingsFieldValue(settingsFieldPillEnds) != "round" {
		t.Fatalf("right should switch to round ends")
	}
	if len(saved) == 0 || saved[len(saved)-1].PillEnds != config.PillEndsRound {
		t.Fatalf("the choice was not persisted: %+v", saved)
	}

	reloaded := NewModel(localfs.New(), dialer, nil, saved[len(saved)-1], nil, nil, "")
	if !reloaded.pillRound {
		t.Fatalf("a saved round choice must survive a restart")
	}
}

func TestSettingsRowsScrollOnShortTerminals(t *testing.T) {
	base := loadedModel(t, newScriptedEngine())
	base.width, base.height = 120, 24

	top := ansi.Strip(openSettingsAt(t, base, settingsFieldMaxParallel).View())
	if !strings.Contains(top, "Max Parallel") || strings.Contains(top, "Scan workers") {
		t.Fatalf("on the first Transfers row the list should start at Max Parallel and not yet show Scan workers:\n%s", top)
	}

	model := openSettingsAt(t, base, settingsFieldScanWorkers)
	bottom := ansi.Strip(model.View())
	if !strings.Contains(bottom, "Scan workers") || strings.Contains(bottom, "Max Parallel") {
		t.Fatalf("on the last Transfers row the list should scroll to Scan workers:\n%s", bottom)
	}
	if lines := strings.Count(bottom, "\n") + 1; lines > model.height {
		t.Fatalf("view is %d lines tall on a %d-row terminal", lines, model.height)
	}
}

// Nothing in Settings is a text field, so left has no caret to move: it
// steps back out to the sections, and never changes the row.
func TestSettingsLeftReturnsToSectionsWithoutChangingTheRow(t *testing.T) {
	model := loadedModel(t, newScriptedEngine())
	model = openSettingsAt(t, model, settingsFieldDensity)
	before := model.density

	for _, key := range []tea.KeyMsg{{Type: tea.KeyLeft}, runes("h")} {
		model = openSettingsAt(t, loadedModel(t, newScriptedEngine()), settingsFieldDensity)
		model = press(t, model, key)
		if model.settingsDetail {
			t.Fatalf("%v left the rows pane focused", key)
		}
		if model.overlay != overlaySettings {
			t.Fatalf("%v closed the overlay; it should only return to the sections", key)
		}
		if model.density != before {
			t.Fatalf("%v changed Density", key)
		}
		if got := model.settingsSection(); got != settingsSectionOf(settingsFieldDensity) {
			t.Fatalf("%v moved to section %d", key, got)
		}
	}
}
