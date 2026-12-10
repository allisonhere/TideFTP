package ui

import (
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

var sgrSequence = regexp.MustCompile(`^\x1b\[([0-9;:]*)m`)

// unpaintedCells returns, per screen row, the columns whose cell is drawn with
// no background color at all: text a style left bare, which shows the
// terminal's own background (or whatever is behind the overlay) instead of the
// panel's.
func unpaintedCells(screen string) map[int][]int {
	out := map[int][]int{}
	for y, line := range strings.Split(screen, "\n") {
		painted, x := false, 0
		for rest := line; rest != ""; {
			if m := sgrSequence.FindStringSubmatch(rest); m != nil {
				painted = applySGRBackground(painted, m[1])
				rest = rest[len(m[0]):]
				continue
			}
			r := []rune(rest)[0]
			rest = rest[len(string(r)):]
			if !painted {
				out[y] = append(out[y], x)
			}
			x += ansi.StringWidth(string(r))
		}
	}
	return out
}

// applySGRBackground folds one SGR sequence's parameters into whether a
// background is currently set.
func applySGRBackground(painted bool, params string) bool {
	if params == "" {
		return false
	}
	parts := strings.Split(strings.ReplaceAll(params, ":", ";"), ";")
	for i := 0; i < len(parts); i++ {
		n, _ := strconv.Atoi(parts[i])
		switch {
		case n == 0 || n == 49:
			painted = false
		case n >= 40 && n <= 47, n >= 100 && n <= 107:
			painted = true
		case n == 48:
			painted = true
			if i+1 < len(parts) {
				switch parts[i+1] {
				case "2":
					i += 4
				case "5":
					i += 2
				}
			}
		case n == 38 || n == 58:
			// Skip the color's own arguments so they are not read as codes.
			if i+1 < len(parts) {
				switch parts[i+1] {
				case "2":
					i += 4
				case "5":
					i += 2
				}
			}
		}
	}
	return painted
}

// Every cell of the settings panel carries the panel's background. A label,
// indent or gap drawn without one leaves a hole where the pane behind (or the
// terminal's own color) shows through.
func TestSettingsPanelPaintsEveryCell(t *testing.T) {
	previous := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(previous) })

	base := loadedModel(t, newScriptedEngine())
	base.width, base.height = 120, 40
	for _, field := range []settingsField{
		settingsFieldTheme, settingsFieldMaxParallel, settingsFieldScanLimit,
		settingsFieldReconnect, settingsFieldEditor, settingsFieldNotify, settingsFieldUpdateStatus,
	} {
		screen := openSettingsAt(t, base, field).View()
		// Row 0 is the app's title bar and the last is its status bar; the
		// panel lives between them.
		for y, cols := range unpaintedCells(screen) {
			if y == 0 || y >= base.height-1 {
				continue
			}
			t.Errorf("settings on %s: row %d has %d unpainted cells, first at columns %v\n%s",
				settingsFieldLabel(field), y, len(cols), cols[:min(6, len(cols))], ansi.Strip(strings.Split(screen, "\n")[y]))
		}
	}
}
