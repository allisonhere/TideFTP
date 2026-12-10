package ui

import (
	"fmt"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/allisonhere/tideui"

	"tideftp/internal/notify"
)

// settingsField names one row in the settings overlay, in display order.
type settingsField int

const (
	// Declared grouped by section (see settingsSectionOf).
	settingsFieldTheme settingsField = iota
	settingsFieldDensity
	settingsFieldShadow
	settingsFieldIcons
	settingsFieldPillEnds
	settingsFieldMaxParallel
	settingsFieldConflict
	settingsFieldVerify
	settingsFieldScanLimit
	settingsFieldScanWorkers
	settingsFieldReconnect
	settingsFieldRecoverInterrupted
	settingsFieldCheckConnectivity
	settingsFieldEditor
	settingsFieldNotify
	// UpdateStatus is an action row whose meaning depends on the update
	// state (check / install / restart), and UpdateIgnore only exists while
	// there is something to ignore — see settingsFieldVisible.
	settingsFieldUpdateCheck
	settingsFieldUpdateStatus
	settingsFieldUpdateIgnore
	settingsFieldChangelog
	settingsFieldCount
)

// settingsToggleChoices is the cycle order for every on/off row (Shadow,
// Icons, Verify, Reconnect). Density has its own two values, since "off"/"on" would
// not read as compact/comfortable.
var settingsToggleChoices = []string{"off", "on"}

// editorCandidates are the editors the Editor row cycles through, if found on
// PATH. probe is the binary to look for; command is what actually runs, so a
// GUI editor can carry the flag that makes it block.
var editorCandidates = []struct{ probe, command string }{
	{"nano", "nano"}, {"vim", "vim"}, {"nvim", "nvim"}, {"vi", "vi"},
	{"micro", "micro"}, {"hx", "hx"}, {"helix", "helix"}, {"emacs", "emacs"},
	{"kak", "kak"}, {"code", "code -w"}, {"subl", "subl -w"}, {"zed", "zed -w"},
}

// editorChoices is the Editor row's cycle order: "auto" plus every candidate
// present on PATH.
func editorChoices() []string {
	choices := []string{"auto"}
	for _, c := range editorCandidates {
		if _, err := exec.LookPath(c.probe); err == nil {
			choices = append(choices, c.command)
		}
	}
	return choices
}

func settingsFieldLabel(field settingsField) string {
	switch field {
	case settingsFieldTheme:
		return "Theme"
	case settingsFieldDensity:
		return "Density"
	case settingsFieldShadow:
		return "Shadow"
	case settingsFieldIcons:
		return "Icons"
	case settingsFieldPillEnds:
		return "Pill ends"
	case settingsFieldMaxParallel:
		return "Max Parallel"
	case settingsFieldScanLimit:
		return "Scan file limit"
	case settingsFieldScanWorkers:
		return "Scan workers"
	case settingsFieldEditor:
		return "Editor"
	case settingsFieldVerify:
		return "Verify"
	case settingsFieldReconnect:
		return "Reconnect"
	case settingsFieldRecoverInterrupted:
		return "Recover interrupted"
	case settingsFieldCheckConnectivity:
		return "Connectivity check"
	case settingsFieldConflict:
		return "If file exists"
	case settingsFieldNotify:
		return "Notify when done"
	case settingsFieldUpdateCheck:
		return "Check for updates"
	case settingsFieldUpdateStatus:
		return "Status"
	case settingsFieldUpdateIgnore:
		return "Ignore this version"
	case settingsFieldChangelog:
		return "Changelog"
	}
	return ""
}

// settingsSectionNames are the sidebar entries, in order.
var settingsSectionNames = []string{"Display", "Transfers", "Connection", "General", "Updates"}

// settingsSectionOf is the index into settingsSectionNames a row belongs to.
// The fields are declared grouped by section, so it is a range test.
func settingsSectionOf(field settingsField) int {
	switch {
	case field <= settingsFieldPillEnds:
		return 0
	case field <= settingsFieldScanWorkers:
		return 1
	case field <= settingsFieldCheckConnectivity:
		return 2
	case field <= settingsFieldNotify:
		return 3
	}
	return 4
}

// settingsGroup is the small heading a row sits under inside its section, or
// "" for none. A heading is drawn whenever it changes from the row above.
func settingsGroup(field settingsField) string {
	switch field {
	case settingsFieldMaxParallel, settingsFieldConflict, settingsFieldVerify:
		return "Queue"
	case settingsFieldScanLimit, settingsFieldScanWorkers:
		return "Folder scans"
	case settingsFieldEditor:
		return "Editing"
	case settingsFieldNotify:
		return "Notifications"
	}
	return ""
}

func (m Model) settingsFieldValue(field settingsField) string {
	switch field {
	case settingsFieldTheme:
		return m.theme.Name
	case settingsFieldDensity:
		return string(m.density)
	case settingsFieldShadow:
		return settingsToggleChoices[boolToIndex(m.shadow)]
	case settingsFieldIcons:
		return settingsToggleChoices[boolToIndex(m.showIcons)]
	case settingsFieldPillEnds:
		return pillEndsName(m.pillRound)
	case settingsFieldMaxParallel:
		return strconv.Itoa(m.maxParallel)
	case settingsFieldScanLimit:
		if m.scanFileLimit == 0 {
			return "unlimited"
		}
		return strconv.Itoa(scanCap(m.scanFileLimit))
	case settingsFieldScanWorkers:
		return strconv.Itoa(scanWorkerCount(m.scanWorkers))
	case settingsFieldEditor:
		if m.editorSetting == "" {
			if got := detectedEditor(); got != "" {
				return "auto (" + got + ")"
			}
			return "auto (none found)"
		}
		return m.editorSetting
	case settingsFieldVerify:
		return settingsToggleChoices[boolToIndex(m.verifyChecksums)]
	case settingsFieldReconnect:
		if !m.autoReconnect {
			return "off"
		}
		return fmt.Sprintf("on · %d tries / %s", len(reconnectDelays), reconnectWindowLabel())
	case settingsFieldRecoverInterrupted:
		if !m.recoverInterruptedTransfers {
			return "off"
		}
		return "on · verified only"
	case settingsFieldCheckConnectivity:
		if !m.checkConnectivity {
			return "off"
		}
		return "on · pauses when offline"
	case settingsFieldConflict:
		if m.defaultConflictPolicy == nil {
			return "ask"
		}
		return strings.ToLower(conflictPolicyLabel(*m.defaultConflictPolicy)) + " · no prompt"
	case settingsFieldNotify:
		switch {
		case !m.notifyOnComplete:
			return "off"
		case !notify.Available():
			return "on · no notification tool found"
		}
		return "on · when the queue finishes"
	case settingsFieldUpdateCheck:
		return settingsToggleChoices[boolToIndex(m.updates.CheckOnStartup)]
	case settingsFieldUpdateStatus:
		return m.settingsUpdateStatus()
	case settingsFieldUpdateIgnore:
		return m.update.latest.Version
	case settingsFieldChangelog:
		return "what's new"
	}
	return ""
}

// settingsUpdateStatus is the Updates row's right-hand text. It doubles as
// the row's meaning: what it says is what enter will act on.
func (m Model) settingsUpdateStatus() string {
	switch m.update.state {
	case updateChecking:
		return "checking…"
	case updateAvailable:
		if m.update.latest.Version == m.updates.DismissedVersion {
			return m.update.latest.Version + " available (ignored)"
		}
		return m.update.latest.Version + " available — enter"
	case updateDownloading, updateInstalling:
		return fmt.Sprintf("installing… %d%%", m.update.percent)
	case updateInstalled:
		return "restart to finish"
	case updateNeedsElevation:
		return "manual install needed — enter"
	case updateFailed:
		return "check failed — enter to retry"
	}
	if !m.update.checked {
		return m.runningVersionLabel() + " — enter to check"
	}
	if m.updates.LastCheckedUnix == 0 {
		return "up to date"
	}
	return "up to date · checked " + relativeSince(time.Unix(m.updates.LastCheckedUnix, 0))
}

// runningVersionLabel names the running build for display.
func (m Model) runningVersionLabel() string {
	if m.version == "" {
		return "dev build"
	}
	return m.version
}

// settingsFieldVisible reports whether a row is shown at all. Every row is
// always visible except Ignore, which only means something once a check has
// actually found a version to ignore.
func (m Model) settingsFieldVisible(field settingsField) bool {
	if field == settingsFieldUpdateIgnore {
		return m.updateAvailable()
	}
	return true
}

// settingsVisibleFields is the rows the overlay draws, in display order. The
// settings cursor indexes into this, not into the enum, so a row appearing or
// vanishing cannot leave the cursor pointing at the wrong setting.
func (m Model) settingsVisibleFields() []settingsField {
	fields := make([]settingsField, 0, int(settingsFieldCount))
	for field := settingsField(0); field < settingsFieldCount; field++ {
		if m.settingsFieldVisible(field) {
			fields = append(fields, field)
		}
	}
	return fields
}

// settingsFieldAt resolves the row cursor to the field under it.
func (m Model) settingsFieldAt(row int) settingsField {
	fields := m.settingsVisibleFields()
	if row < 0 || row >= len(fields) {
		return settingsFieldTheme
	}
	return fields[row]
}

// clampSettingsCursor keeps the cursor inside the visible rows. It matters
// after anything that can remove one — pressing Ignore retires the very row
// the cursor is sitting on.
func (m *Model) clampSettingsCursor() {
	m.settingsCursor = min(max(0, m.settingsCursor), max(0, len(m.settingsVisibleFields())-1))
}

// settingsSectionRows is the cursor positions (indexes into the visible
// fields) of the rows in a section.
func (m Model) settingsSectionRows(section int) []int {
	var rows []int
	for i, field := range m.settingsVisibleFields() {
		if settingsSectionOf(field) == section {
			rows = append(rows, i)
		}
	}
	return rows
}

// settingsSection is the section the cursor is in.
func (m Model) settingsSection() int {
	return settingsSectionOf(m.settingsFieldAt(m.settingsCursor))
}

// moveSettingsSection steps to the next (or previous) section, wrapping, and
// puts the cursor on its first row.
func (m *Model) moveSettingsSection(delta int) {
	n := len(settingsSectionNames)
	next := ((m.settingsSection()+delta)%n + n) % n
	if rows := m.settingsSectionRows(next); len(rows) > 0 {
		m.settingsCursor = rows[0]
	}
}

// moveSettingsCursor steps to the next (or previous) row of the current
// section, wrapping inside it.
func (m *Model) moveSettingsCursor(delta int) {
	rows := m.settingsSectionRows(m.settingsSection())
	if len(rows) == 0 {
		return
	}
	at := slices.Index(rows, m.settingsCursor)
	m.settingsCursor = rows[((at+delta)%len(rows)+len(rows))%len(rows)]
}

// openSettings shows the overlay on the sections pane, at the top.
func (m *Model) openSettings() {
	m.overlay = overlaySettings
	m.settingsCursor = 0
	m.settingsDetail = false
}

// themeIndex finds name's position among themes, defaulting to 0 (an
// unknown name should not happen — m.theme.Name always comes from
// appThemes() itself — but cycling has to land somewhere rather than
// panic if it ever did).
func themeIndex(name string, themes []tideui.Theme) int {
	for i, theme := range themes {
		if theme.Name == name {
			return i
		}
	}
	return 0
}

// cycleSettingsField changes the value of the row under the cursor and
// applies it live, without leaving the settings overlay. Theme steps to
// the next/previous entry in appThemes(), wrapping — the same live-preview
// feel the full picker (opened via enter, or `t` outside Settings) gives
// while browsing, just one theme at a time instead of a scrollable list.
// Density/Shadow/Icons are two-valued, so direction only matters for
// picking which of the two to land on when it's a real toggle (Shadow,
// Icons just flip); Max Parallel is the one row where direction actually
// counts, reusing adjustMaxParallel's own clamp and persistence.
func (m *Model) cycleSettingsField(direction int) tea.Cmd {
	field := m.settingsFieldAt(m.settingsCursor)
	switch field {
	case settingsFieldUpdateStatus, settingsFieldUpdateIgnore, settingsFieldChangelog:
		// Action rows. h/l must not fire a network check or an install just
		// because the user arrowed across the list.
		return nil
	case settingsFieldUpdateCheck:
		m.updates.CheckOnStartup = !m.updates.CheckOnStartup
		if m.updates.CheckOnStartup {
			m.setStatus("update check on startup: on")
		} else {
			m.setStatus("update check on startup: off")
		}
		return m.persist()
	case settingsFieldTheme:
		themes := appThemes()
		next := ((themeIndex(m.theme.Name, themes)+direction)%len(themes) + len(themes)) % len(themes)
		m.theme = themes[next]
		if m.theme.Name == themeNameMatchOmarchy {
			if t, ok := resolveOmarchyTheme(); ok {
				m.theme = t
			}
		}
	case settingsFieldDensity:
		if m.density == tideui.Compact {
			m.density = tideui.Comfortable
		} else {
			m.density = tideui.Compact
		}
	case settingsFieldShadow:
		m.shadow = !m.shadow
	case settingsFieldIcons:
		m.showIcons = !m.showIcons
	case settingsFieldPillEnds:
		m.pillRound = !m.pillRound
	case settingsFieldMaxParallel:
		return m.adjustMaxParallel(direction)
	case settingsFieldScanLimit:
		cur := slices.Index(scanFileLimits, m.scanFileLimit)
		if cur < 0 {
			cur = slices.Index(scanFileLimits, defaultScanFileLimit)
		}
		m.scanFileLimit = scanFileLimits[((cur+direction)%len(scanFileLimits)+len(scanFileLimits))%len(scanFileLimits)]
	case settingsFieldScanWorkers:
		m.scanWorkers = min(max(scanWorkerCount(m.scanWorkers)+direction, 1), maxScanWorkers)
	case settingsFieldEditor:
		choices := editorChoices()
		cur := slices.Index(choices, m.editorSetting)
		if m.editorSetting == "" || cur < 0 {
			cur = 0
		}
		next := ((cur+direction)%len(choices) + len(choices)) % len(choices)
		if next == 0 {
			m.editorSetting = ""
		} else {
			m.editorSetting = choices[next]
		}
	case settingsFieldVerify:
		m.verifyChecksums = !m.verifyChecksums
	case settingsFieldReconnect:
		m.autoReconnect = !m.autoReconnect
		if !m.autoReconnect {
			m.cancelReconnect()
		}
	case settingsFieldRecoverInterrupted:
		m.recoverInterruptedTransfers = !m.recoverInterruptedTransfers
		if !m.recoverInterruptedTransfers {
			for i := range m.transfers {
				if m.transfers[i].RetryOnReconnect {
					m.transfers[i].RetryOnReconnect = false
					m.transfers[i].Message = "interrupted — retry with R"
				}
			}
		}
	case settingsFieldNotify:
		m.notifyOnComplete = !m.notifyOnComplete
		m.notifyPending = false
	case settingsFieldConflict:
		// ask, then each policy in order, wrapping.
		n := int(conflictPolicyCount) + 1
		cur := 0
		if m.defaultConflictPolicy != nil {
			cur = int(*m.defaultConflictPolicy) + 1
		}
		next := ((cur+direction)%n + n) % n
		if next == 0 {
			m.defaultConflictPolicy = nil
		} else {
			p := conflictPolicy(next - 1)
			m.defaultConflictPolicy = &p
		}
	case settingsFieldCheckConnectivity:
		m.checkConnectivity = !m.checkConnectivity
		if !m.checkConnectivity {
			// Turning the check off must also release a queue it is holding;
			// otherwise the setting reads "off" while the queue stays paused.
			m.resetConnectivity()
		}
	}
	m.setStatus(fmt.Sprintf("%s: %s", settingsFieldLabel(field), m.settingsFieldValue(field)))
	if field == settingsFieldTheme {
		if m.theme.Name == themeNameMatchOmarchy {
			return tea.Batch(m.persist(), m.startOmarchyWatch())
		}
		m.omarchyWatching = false
	}
	return m.persist()
}

// activateSettingsField is what enter does on the row under the cursor.
// Every row but Theme just cycles forward, the same as l/right; Theme
// instead opens the full picker to browse/search/preview, since h/l
// already cover quick live cycling one at a time without leaving Settings.
func (m *Model) activateSettingsField() tea.Cmd {
	switch m.settingsFieldAt(m.settingsCursor) {
	case settingsFieldTheme:
		m.overlay = overlayTheme
		m.themePicker.Open(m.theme.Name)
		return nil
	case settingsFieldUpdateStatus:
		return m.activateUpdateRow()
	case settingsFieldChangelog:
		m.openChangelog()
		return nil
	case settingsFieldUpdateIgnore:
		cmd := m.dismissUpdate()
		// The row the cursor was on has just retired itself.
		m.clampSettingsCursor()
		return cmd
	}
	return m.cycleSettingsField(1)
}

// handleSettingsKey routes keys while the settings overlay is open. Like
// TideMail's settings it has two panes: the sections on the left and the
// rows of the highlighted section on the right. In the sections pane up/down
// pick a section and right (or enter) steps into it. In the rows pane up/down
// pick a row, right/space change it forward and - back (live), enter activates
// it (see activateSettingsField), and left or esc step back out to the
// sections: with no text field to edit, left never has a caret to move. Every
// row applies and persists as it changes, so there is nothing to save.
func (m *Model) handleSettingsKey(msg tea.KeyMsg) tea.Cmd {
	key := msg.String()
	if key == "q" || key == "," {
		m.overlay = overlayNone
		return nil
	}
	if !m.settingsDetail {
		switch key {
		case "esc":
			m.overlay = overlayNone
		case "up", "k":
			m.moveSettingsSection(-1)
		case "down", "j":
			m.moveSettingsSection(1)
		case "right", "l", "enter", "tab":
			m.settingsDetail = true
		}
		return nil
	}
	switch key {
	case "esc":
		m.settingsDetail = false
	case "up", "k", "shift+tab":
		m.moveSettingsCursor(-1)
	case "down", "j", "tab":
		m.moveSettingsCursor(1)
	case "left", "h":
		// Nothing in Settings is a text field, so left is never needed for
		// moving a caret: it always steps back out to the sections.
		m.settingsDetail = false
	case "right", "l", "+", "=", " ":
		return m.cycleSettingsField(1)
	case "-", "_":
		return m.cycleSettingsField(-1)
	case "enter":
		return m.activateSettingsField()
	}
	return nil
}
