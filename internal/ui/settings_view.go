package ui

// The settings overlay, laid out the way TideMail lays out its settings: the
// sections down the left, the rows of the highlighted section on the right.
// A focused row is marked by a rail and a brighter label rather than a filled
// bar; toggles read "● on" / "○ off"; and a quiet "· hint" line under a row
// says what it does. The keys live in settings.go.

import (
	"fmt"
	"strings"

	"github.com/allisonhere/tideui"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"tideftp/internal/notify"
)

// settingsKind is how a row is drawn and what its right-hand side means.
type settingsKind int

const (
	settingsKindPicker settingsKind = iota // left/right steps through values
	settingsKindToggle                     // on or off
	settingsKindAction                     // enter does something
)

func settingsFieldKind(field settingsField) settingsKind {
	switch field {
	case settingsFieldShadow, settingsFieldIcons, settingsFieldVerify,
		settingsFieldReconnect, settingsFieldRecoverInterrupted, settingsFieldCheckConnectivity,
		settingsFieldNotify, settingsFieldUpdateCheck:
		return settingsKindToggle
	case settingsFieldUpdateStatus, settingsFieldUpdateIgnore, settingsFieldChangelog:
		return settingsKindAction
	}
	return settingsKindPicker
}

// settingsToggleOn is the state of a toggle row.
func (m Model) settingsToggleOn(field settingsField) bool {
	switch field {
	case settingsFieldShadow:
		return m.shadow
	case settingsFieldIcons:
		return m.showIcons
	case settingsFieldVerify:
		return m.verifyChecksums
	case settingsFieldReconnect:
		return m.autoReconnect
	case settingsFieldRecoverInterrupted:
		return m.recoverInterruptedTransfers
	case settingsFieldCheckConnectivity:
		return m.checkConnectivity
	case settingsFieldNotify:
		return m.notifyOnComplete
	case settingsFieldUpdateCheck:
		return m.updates.CheckOnStartup
	}
	return false
}

// settingsFieldHint is the line of explanation under a row.
func (m Model) settingsFieldHint(field settingsField) string {
	switch field {
	case settingsFieldTheme:
		return "right and - step through themes; enter browses them"
	case settingsFieldDensity:
		return "comfortable adds spacing; compact fits more rows"
	case settingsFieldShadow:
		return "a soft shadow behind dialogs and panels"
	case settingsFieldIcons:
		return "file-type icons in the panes; off falls back to plain markers"
	case settingsFieldPillEnds:
		return "round needs a Nerd Font or Powerline-patched font"
	case settingsFieldMaxParallel:
		return "how many transfers run at once (+ and - also change it)"
	case settingsFieldConflict:
		return "what to do when the destination file exists"
	case settingsFieldVerify:
		return "compare SHA-256 of both ends after each transfer (doubles the read cost)"
	case settingsFieldScanLimit:
		return "the most files a folder scan queues before it stops early"
	case settingsFieldScanWorkers:
		return "how many folders a scan lists at once"
	case settingsFieldReconnect:
		return fmt.Sprintf("redial with backoff after a dropped connection: %d tries over %s", len(reconnectDelays), reconnectWindowLabel())
	case settingsFieldRecoverInterrupted:
		return "after a reconnect, resume transfers that were interrupted"
	case settingsFieldCheckConnectivity:
		return "on back-to-back failures, check the link and pause the queue"
	case settingsFieldEditor:
		return "what e opens; auto tries $VISUAL, $EDITOR, then git's editor"
	case settingsFieldNotify:
		if m.notifyOnComplete && !notify.Available() {
			return "no notification tool found; install notify-send"
		}
		return "a desktop notification when the last transfer in the queue finishes"
	case settingsFieldUpdateCheck:
		return "look for a newer release each time TideFTP starts"
	case settingsFieldUpdateStatus:
		return "enter checks, installs or restarts, as the update needs"
	case settingsFieldUpdateIgnore:
		return "stop announcing this version; a later release still shows"
	case settingsFieldChangelog:
		return "release notes for this and earlier versions"
	}
	return ""
}

// settingsPalette is the handful of colors the overlay draws with, all
// resolved against the modal surface so every one is readable on it.
type settingsPalette struct {
	surface, text, muted, accent, border lipgloss.Color
	plain                                bool
}

func (m Model) settingsPaletteFor(renderer tideui.Renderer) settingsPalette {
	pills := m.pillPaletteFor(renderer)
	theme := renderer.Styles.Theme
	border := theme.OverlayBorder
	if border == "" {
		border = theme.Border
	}
	return settingsPalette{
		surface: pills.surface,
		text:    pills.text,
		muted:   readableOn(mixColors(pills.surface, pills.text, 0.55), pills.surface, dimMinContrast),
		accent:  readableOn(theme.BorderFocus, pills.surface, textMinContrast),
		border:  border,
		plain:   pills.plain,
	}
}

func (p settingsPalette) style(fg lipgloss.Color) lipgloss.Style {
	return lipgloss.NewStyle().Background(p.surface).Foreground(fg)
}

// rail is the two-cell marker in front of the focused row.
func (p settingsPalette) rail(active bool) string {
	if !active {
		return p.style(p.text).Render("  ")
	}
	glyph := "▌ "
	if p.plain {
		glyph = "> "
	}
	return p.style(p.accent).Bold(true).Render(glyph)
}

// fit renders s as exactly one line of width columns on the surface.
func (p settingsPalette) fit(s string, width int) string {
	return clampView(ansi.Truncate(s, width, ""), width, 1, p.surface)
}

// settingsBodyRows is the height of the two panes: tall enough for a section
// to be useful, short enough to leave the app's title and status rows alone.
// The panel adds six rows of its own: border, padding, the blank line and
// hints, padding, border.
func (m Model) settingsBodyRows() int {
	return min(21, max(8, m.height-11))
}

// settingsPanelWidth is the width of the panel's inside; the border adds two
// more columns. It is a floating panel, not a full-screen takeover.
func (m Model) settingsPanelWidth() int {
	return min(100, max(44, m.width-6))
}

func (m Model) renderSettings(renderer tideui.Renderer) *tideui.Overlay {
	p := m.settingsPaletteFor(renderer)
	width := m.settingsPanelWidth()
	contentWidth := width - 4
	leftW := min(18, max(12, contentWidth/4))
	rightW := contentWidth - leftW - 1
	height := m.settingsBodyRows()

	left := m.settingsSidebar(p, leftW, height)
	right := m.settingsDetailPane(p, rightW, height)
	sepGlyph := "│"
	if p.plain {
		sepGlyph = "|"
	}
	sep := p.style(p.border).Render(sepGlyph)

	rows := make([]string, 0, height+2)
	for i := range height {
		rows = append(rows, left[i]+sep+right[i])
	}
	rows = append(rows, "")
	if m.settingsDetail {
		rows = append(rows, renderer.RenderSoftHints(contentWidth,
			tideui.SoftHint{Key: "up/down", Label: "field"},
			tideui.SoftHint{Key: "right", Label: "change"},
			tideui.SoftHint{Key: "-", Label: "previous"},
			tideui.SoftHint{Key: "enter", Label: "select"},
			tideui.SoftHint{Key: "left/esc", Label: "sections"},
		))
	} else {
		rows = append(rows, renderer.RenderSoftHints(contentWidth,
			tideui.SoftHint{Key: "up/down", Label: "section"},
			tideui.SoftHint{Key: "right", Label: "edit"},
			tideui.SoftHint{Key: "esc", Label: "close"},
		))
	}
	overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "tideftp", Title: "settings", Width: width, Content: renderer.RenderSoftBody(width, strings.Join(rows, "\n"))})
	return &overlay
}

// settingsSidebar lists the sections, the highlighted one in capitals and the
// accent color, the rest quiet.
func (m Model) settingsSidebar(p settingsPalette, width, height int) []string {
	current := m.settingsSection()
	lines := make([]string, 0, height)
	for i, name := range settingsSectionNames {
		if i > 0 {
			lines = append(lines, p.fit("", width))
		}
		label := p.style(p.muted).Render(name)
		if i == current {
			label = p.style(p.accent).Bold(true).Render(strings.ToUpper(name))
		}
		lines = append(lines, p.fit(p.rail(i == current && !m.settingsDetail)+label, width))
	}
	for len(lines) < height {
		lines = append(lines, p.fit("", width))
	}
	return lines[:height]
}

// settingsDetailPane is the title and rows of the current section, scrolled to
// keep the focused row in view.
func (m Model) settingsDetailPane(p settingsPalette, width, height int) []string {
	current := m.settingsSection()
	title := p.rail(m.settingsDetail) + p.style(p.accent).Bold(true).Render(settingsSectionNames[current])
	out := []string{p.fit(title, width), p.fit("", width)}

	body, anchor := m.settingsRows(p, width, current)
	room := max(1, height-len(out))
	offset := 0
	if len(body) > room {
		offset = min(max(0, anchor-room/2), len(body)-room)
	}
	out = append(out, body[offset:min(len(body), offset+room)]...)
	for len(out) < height {
		out = append(out, p.fit("", width))
	}
	return out[:height]
}

// settingsRows renders every visible row of a section, with its group
// headings and hints, and reports the line the focused row starts on.
func (m Model) settingsRows(p settingsPalette, width, section int) (lines []string, anchor int) {
	labelW := min(24, max(12, width/2))
	group := ""
	for i, field := range m.settingsVisibleFields() {
		if settingsSectionOf(field) != section {
			continue
		}
		if g := settingsGroup(field); g != group {
			group = g
			if g != "" {
				lines = append(lines, p.fit(p.style(p.accent).Render("  "+g), width), p.fit("", width))
			}
		}
		focused := m.settingsDetail && i == m.settingsCursor
		if i == m.settingsCursor {
			anchor = len(lines)
		}
		lines = append(lines, p.fit(m.settingsRow(p, field, focused, width, labelW), width))
		hint := m.settingsFieldHint(field)
		hintFg := p.muted
		if focused {
			hintFg = p.text
		}
		prefix := "  · "
		if p.plain {
			prefix = "    "
		}
		// One line, cut with an ellipsis if it does not fit: a hint that
		// wraps makes the row stack taller than it looks and shoves the
		// rows below it around as you move.
		lines = append(lines, p.fit(p.style(hintFg).Faint(!focused).Render(prefix+short(hint, max(8, width-len(prefix)))), width))
		lines = append(lines, p.fit("", width))
	}
	return lines, anchor
}

// settingsRow is one row: marker, label, and the control for its kind.
func (m Model) settingsRow(p settingsPalette, field settingsField, focused bool, width, labelW int) string {
	labelFg := p.muted
	if focused {
		labelFg = p.text
	}
	label := p.style(labelFg).Width(labelW).Render(short(settingsFieldLabel(field), labelW-1))

	controlW := max(1, width-2-labelW)
	var control string
	switch settingsFieldKind(field) {
	case settingsKindToggle:
		control = m.settingsToggleControl(p, m.settingsToggleOn(field), focused)
	case settingsKindAction:
		control = p.style(p.text).Render(m.settingsFieldValue(field))
		control += settingsTrailer(p, controlW-lipgloss.Width(control), "›", "enter")
	default:
		control = p.style(p.text).Render(m.settingsFieldValue(field))
		control += settingsTrailer(p, controlW-lipgloss.Width(control), "‹›", "<>")
	}
	return p.rail(focused) + label + control
}

// settingsTrailer right-aligns a quiet marker in the space left of a control.
func settingsTrailer(p settingsPalette, room int, glyph, plain string) string {
	if p.plain {
		glyph = plain
	}
	gap := room - lipgloss.Width(glyph)
	if gap < 1 {
		return ""
	}
	return p.style(p.text).Render(strings.Repeat(" ", gap)) + p.style(p.muted).Render(glyph)
}

func (m Model) settingsToggleControl(p settingsPalette, on, focused bool) string {
	glyph, word := "○", "off"
	glyphFg, wordFg := p.muted, p.muted
	if on {
		glyph, word = "●", "on"
		glyphFg, wordFg = p.accent, p.text
	}
	if focused && !on {
		wordFg = p.text
	}
	if p.plain {
		glyph = "[ ]"
		if on {
			glyph = "[x]"
		}
	}
	return p.style(glyphFg).Render(glyph) + p.style(wordFg).Render(" "+word)
}
