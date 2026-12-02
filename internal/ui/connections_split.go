package ui

// The wide layout of the connection manager: the list on the left, and on the
// right either a read-only card for whatever is highlighted or, while a
// connection is being edited, the editor. The list stays on screen behind the
// editor, so it is always clear which connection is being changed and where
// esc goes back to. Terminals too small for it get the single-column layout.

import (
	"fmt"
	"strings"
	"time"

	"github.com/allisonhere/tideui"
	"github.com/charmbracelet/lipgloss"

	"tideftp/internal/session"
)

const (
	// splitMinWidth and splitMinHeight are the smallest terminal that gets
	// the split layout.
	splitMinWidth  = 96
	splitMinHeight = 32
	// splitSepWidth is the gap between the columns: padding, a rule, a space.
	splitSepWidth = 4
	// splitBodyRows and splitHintRows fix the height of the panel. It is the
	// same whether you are browsing or editing, with one row selected or
	// many, so the overlay never jumps as you move: the columns are padded to
	// the taller of the two layouts (the editor with every row showing and a
	// message under it), and the footer always holds three lines.
	splitBodyRows = 21
	splitHintRows = 3
	// splitMessageLines is how many lines of editor message fit under the
	// form; a longer one is cut with an ellipsis.
	splitMessageLines = 2
)

// useSplit reports whether the terminal is big enough for the two-column
// layout.
func (m Model) useSplit() bool {
	return m.width >= splitMinWidth && m.height >= splitMinHeight
}

// padRows appends blank lines until rows is n long. A longer slice is left
// alone: clipping is the caller's decision.
func padRows(rows []string, n int) []string {
	for len(rows) < n {
		rows = append(rows, "")
	}
	return rows
}

// wrapWords breaks text into lines no wider than width, on spaces.
func wrapWords(text string, width int) []string {
	if width < 8 {
		return []string{text}
	}
	var lines []string
	line := ""
	for _, word := range strings.Fields(text) {
		switch {
		case line == "":
			line = word
		case len([]rune(line))+1+len([]rune(word)) <= width:
			line += " " + word
		default:
			lines = append(lines, line)
			line = word
		}
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}

// messageLines wraps a message to width and cuts it to splitMessageLines,
// ending the last line with an ellipsis, so a long error cannot make a fixed
// height panel grow.
func messageLines(message string, width int) []string {
	lines := wrapWords(message, width)
	if len(lines) > splitMessageLines {
		lines = lines[:splitMessageLines]
		lines[splitMessageLines-1] = strings.TrimRight(lines[splitMessageLines-1], " ") + "…"
	}
	return lines
}

// splitLines flattens rendered blocks that may contain line breaks (a wrapped
// style) into single lines, so columns can be zipped row by row.
func splitLines(blocks []string) []string {
	var out []string
	for _, b := range blocks {
		out = append(out, strings.Split(b, "\n")...)
	}
	return out
}

// renderManagerSplit draws the two-column manager for both browsing and
// editing; which one is decided by the overlay.
func (m Model) renderManagerSplit(renderer tideui.Renderer) *tideui.Overlay {
	editing := m.overlay == overlayConnect
	width := min(112, m.width-6)
	contentWidth := width - 4
	leftW := min(40, contentWidth*2/5)
	rightW := contentWidth - leftW - splitSepWidth

	left := splitLines(m.managerListColumn(renderer, leftW, editing))
	var right []string
	if editing {
		right = splitLines(m.managerFormColumn(renderer, rightW))
	} else {
		right = splitLines(m.managerDetailColumn(renderer, rightW))
	}

	height := max(splitBodyRows, len(left), len(right))
	blankLeft := renderer.RenderSoftRow(tideui.SoftRow{}, leftW)
	blankRight := renderer.RenderSoftRow(tideui.SoftRow{}, rightW)
	for len(left) < height {
		left = append(left, blankLeft)
	}
	for len(right) < height {
		right = append(right, blankRight)
	}
	sep := renderer.RenderSoftRow(tideui.SoftRow{Text: m.glyph(renderer, "│", "|"), Muted: true}, splitSepWidth)

	rows := make([]string, 0, height+splitHintRows+1)
	for i := range height {
		rows = append(rows, left[i]+sep+right[i])
	}
	rows = append(rows, "")

	title := "connections"
	var footer []string
	switch {
	case editing:
		title = m.connectOverlayTitle()
		footer = m.connectEditorFooter(renderer, contentWidth)
	case m.conns.confirmDeleteID != "":
		label := "this connection"
		if idx := m.profileIndexByID(m.conns.confirmDeleteID); idx >= 0 {
			label = m.profiles[idx].Label()
		}
		footer = []string{renderer.Styles.StatusError.Width(contentWidth).Render("Delete " + label + "?  enter deletes · any other key cancels")}
	default:
		footer = m.connListHints(renderer, contentWidth)
	}
	rows = append(rows, padRows(footer, splitHintRows)...)

	overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "tideftp", Title: title, Width: width, Content: renderer.RenderSoftBody(width, strings.Join(rows, "\n"))})
	return &overlay
}

// managerListColumn is the left column: the search line and a window onto the
// rows. While editing, the list is dimmed and only the connection being edited
// stays highlighted.
func (m Model) managerListColumn(renderer tideui.Renderer, w int, editing bool) []string {
	query, idle := "Press / to search", true
	if m.conns.searching || m.conns.query != "" {
		query, idle = "/ "+m.conns.query, false
		if m.conns.searching && !editing {
			query += "|"
		}
	}
	rows := []string{
		renderer.RenderSoftRow(tideui.SoftRow{Text: query, Muted: idle || editing}, w),
		renderer.RenderSoftRow(tideui.SoftRow{}, w),
	}

	list := m.connRows()
	cursor := min(max(m.conns.cursor, 0), len(list)-1)
	offset := scrollWindow(cursor, m.conns.offset, connVisibleRows, len(list))
	now := time.Now()
	matches := 0
	for _, r := range list {
		if r.kind == connRowProfile || r.kind == connRowQuick {
			matches++
		}
	}
	if matches == 0 && m.conns.query != "" {
		rows = append(rows, renderer.RenderSoftRow(tideui.SoftRow{Text: "No match", Muted: true}, w))
	}
	for i := offset; i < min(len(list), offset+connVisibleRows); i++ {
		r := list[i]
		row := m.connRowContent(renderer, r, true, now)
		if editing {
			// The highlight belongs to the form while it is being edited. The
			// list stays as context, dimmed, with the connection being
			// edited left at full strength so it can still be told apart.
			row.Selected = false
			row.Muted = !(r.kind == connRowProfile && m.connectForm.id != "" && m.profiles[r.profile].ID == m.connectForm.id)
		} else {
			row.Selected = i == cursor
			row.Muted = row.Muted && !row.Selected
		}
		rows = append(rows, renderer.RenderSoftRow(row, w))
	}
	if len(list) > connVisibleRows {
		rows = append(rows, renderer.RenderSoftRow(tideui.SoftRow{
			Text:  fmt.Sprintf("%d–%d of %d", offset+1, min(len(list), offset+connVisibleRows), len(list)),
			Muted: true,
		}, w))
	}
	return rows
}

// detailRows renders label/value pairs, then an optional muted paragraph.
func detailRows(renderer tideui.Renderer, w int, pairs [][2]string, note string) []string {
	var rows []string
	for _, p := range pairs {
		if p[1] == "" {
			continue
		}
		rows = append(rows, renderer.RenderSoftRow(tideui.SoftRow{Text: p[0], Suffix: p[1]}, w))
	}
	if note != "" {
		rows = append(rows, renderer.RenderSoftRow(tideui.SoftRow{}, w))
		for _, line := range wrapWords(note, w-4) {
			rows = append(rows, renderer.RenderSoftRow(tideui.SoftRow{Text: line, Muted: true}, w))
		}
	}
	return rows
}

// portLabel is the port to show: the saved one, or the protocol's default.
func portLabel(t session.Target) string {
	if t.Port != 0 {
		return fmt.Sprint(t.Port)
	}
	return fmt.Sprintf("%d (default)", session.DefaultPort(t.Protocol))
}

// authLabel is how a target authenticates, in the editor's own words.
func authLabel(t session.Target) string {
	if t.Protocol == session.ProtocolSFTP {
		return connectAuthChoices[authIndex(t.Auth)]
	}
	return "password"
}

// managerDetailColumn is the right column while browsing: a card for the
// highlighted row.
func (m Model) managerDetailColumn(renderer tideui.Renderer, w int) []string {
	list := m.connRows()
	row := list[min(max(m.conns.cursor, 0), len(list)-1)]
	title := func(text, badge string) []string {
		return []string{
			renderer.RenderSoftRow(tideui.SoftRow{Text: text, Suffix: badge}, w),
			renderer.RenderSoftRow(tideui.SoftRow{}, w),
		}
	}

	switch row.kind {
	case connRowProfile:
		p := m.profiles[row.profile]
		badge := m.cardStatusBadge(renderer, row.profile)
		pairs := [][2]string{
			{"Protocol", p.Protocol},
			{"Host", p.Host},
			{"Port", portLabel(p)},
			{"User", p.User},
			{"Auth", authLabel(p)},
		}
		if p.Protocol == session.ProtocolSFTP && p.Auth != session.AuthPassword {
			pairs = append(pairs, [2]string{"Identity", p.IdentityFile})
		}
		start := p.StartPath
		if start == "" {
			start = "/"
		}
		last := "never"
		if ago := formatAgo(p.LastUsed, time.Now()); ago != "" {
			last = ago
		}
		pairs = append(pairs, [2]string{"Start path", start}, [2]string{"Last used", last})
		if n := len(p.Bookmarks); n > 0 {
			pairs = append(pairs, [2]string{"Bookmarks", fmt.Sprint(n)})
		}
		if advancedIsCustom(p) {
			if p.Protocol == session.ProtocolSFTP {
				pairs = append(pairs, [2]string{"Known hosts", p.KnownHosts})
				if p.HostKeyPolicy != session.HostKeyAsk {
					pairs = append(pairs, [2]string{"Host keys", p.HostKeyPolicy})
				}
			} else if p.FTPSInsecure {
				pairs = append(pairs, [2]string{"Certificate", "not verified"})
			} else {
				pairs = append(pairs, [2]string{"CA file", p.FTPSCAFile})
			}
		}
		return append(title(p.Label(), badge), detailRows(renderer, w, pairs, "")...)

	case connRowQuick:
		t := row.quick
		start := t.StartPath
		if start == "" {
			start = "/"
		}
		pairs := [][2]string{
			{"Protocol", t.Protocol},
			{"Host", t.Host},
			{"Port", portLabel(t)},
			{"User", t.User},
			{"Start path", start},
		}
		return append(title("Quick connect", "not saved"), detailRows(renderer, w, pairs,
			"Enter connects once and leaves nothing behind. Ctrl+e opens it in the editor so you can save it.")...)

	default: // connRowNew
		return append(title("New connection", ""), detailRows(renderer, w, nil,
			"Start from a blank form. To connect without saving anything, paste sftp://user@host/path into the search line instead. Press alt+i to import hosts from your SSH config.")...)
	}
}

// managerFormColumn is the right column while editing: the editor's rows, and
// its message line.
func (m Model) managerFormColumn(renderer tideui.Renderer, w int) []string {
	heading := m.connectOverlayTitle()
	heading = strings.ToUpper(heading[:1]) + heading[1:]
	rows := []string{
		renderer.RenderSoftRow(tideui.SoftRow{Text: heading}, w),
		renderer.RenderSoftRow(tideui.SoftRow{}, w),
	}
	rows = append(rows, m.connectFieldRows(renderer, w)...)
	rows = append(rows, m.connectMessageRows(renderer, w)...)
	return rows
}

// connectFieldRows renders the editor's rows. Both layouts use it, so they
// cannot drift apart.
func (m Model) connectFieldRows(renderer tideui.Renderer, w int) []string {
	var rows []string
	for field := connectField(0); field < connectFieldCount; field++ {
		if !m.connectFieldVisible(field) {
			continue
		}
		if field == connectFieldAdvanced || field == connectFieldTest {
			rows = append(rows, renderer.RenderSoftRow(tideui.SoftRow{}, w))
		}
		row := tideui.SoftRow{
			Text:     connectFieldLabel(field),
			Suffix:   m.connectFieldDisplay(field),
			Selected: field == m.connectField,
		}
		switch field {
		case connectFieldTest:
			row.Suffix = "ctrl+t"
		case connectFieldAction:
			row.Text = "Save & connect"
			if m.connectForm.quick {
				row.Text = "Connect"
			}
			row.Suffix = "ctrl+g"
		}
		rows = append(rows, renderer.RenderSoftRow(row, w))
	}
	return rows
}

// connectMessageRows is what the editor says under its rows: a test result or
// other note, or the last error, as a green, red or yellow pill with the detail
// beside it. Empty when there is nothing to say.
func (m Model) connectMessageRows(renderer tideui.Renderer, w int) []string {
	blank := renderer.RenderSoftRow(tideui.SoftRow{}, w)
	switch {
	case m.connectForm.noteLabel != "":
		return append([]string{blank}, m.noteLines(renderer, w, m.connectForm.noteTone, m.connectForm.noteLabel, m.connectForm.note)...)
	case m.statusErr:
		return append([]string{blank}, m.noteLines(renderer, w, toneStop, "✗ Error", m.status)...)
	case m.connectFieldVisible(connectFieldPassword) && m.connectField == connectFieldPassword:
		rows := []string{blank}
		for _, line := range messageLines("Leave blank to use the environment variable, if one is set.", w-4) {
			rows = append(rows, renderer.RenderSoftRow(tideui.SoftRow{Text: line, Muted: true}, w))
		}
		return rows
	}
	return nil
}

// connectEditorFooter is the editor's footer: its key pills, with connecting
// in green and deleting in red.
func (m Model) connectEditorFooter(renderer tideui.Renderer, width int) []string {
	first := []pillHint{
		{key: "tab", label: "next"},
		{key: "←/→", label: "change"},
		{key: "ctrl+u", label: "clear"},
		{key: "ctrl+←", label: "list"},
		{key: "esc", label: "back", tone: toneStop},
	}
	if m.connectField == connectFieldIdentity && m.connectFieldVisible(connectFieldIdentity) {
		// Make room: the clear hint is the one to give up on this row.
		first = append(first[:2:2], first[3:]...)
		first = append(first, pillHint{key: "ctrl+b", label: "browse"})
	}
	second := []pillHint{
		{key: "ctrl+g", label: "connect", tone: toneGo},
		{key: "ctrl+s", label: "save"},
		{key: "ctrl+t", label: "test"},
	}
	if m.connectForm.id != "" {
		second = append(second, pillHint{key: "ctrl+x", label: "delete", tone: toneStop})
	}
	footer := []string{m.pillHints(renderer, width, first...), m.pillHints(renderer, width, second...)}
	if m.conn != nil {
		footer = append(footer, m.pillHints(renderer, width, pillHint{key: "ctrl+d", label: "disconnect", tone: toneStop}))
	}
	return footer
}

// connListHints is the list's footer. Search and import are keys, not rows.
func (m Model) connListHints(renderer tideui.Renderer, width int) []string {
	esc := "close"
	if m.conns.searching {
		esc = "stop searching"
	}
	return []string{
		m.pillHints(renderer, width,
			pillHint{key: "enter", label: "connect", tone: toneGo},
			pillHint{key: "→", label: "edit"},
			pillHint{key: "ctrl+n", label: "new"},
			pillHint{key: "ctrl+d", label: "duplicate"}),
		m.pillHints(renderer, width,
			pillHint{key: "ctrl+x", label: "delete", tone: toneStop},
			pillHint{key: "/", label: "search"},
			pillHint{key: "↑/↓", label: "select"},
			pillHint{key: "alt+i", label: "import"},
			pillHint{key: "esc", label: esc, tone: toneStop}),
	}
}

// cardStatusBadge is the status dot and word in the card's upper right: the
// same dot as the top bar, in the same colors, for this profile. It sits on the
// panel surface with a background of its own on both parts, since a style that
// resets mid-row would otherwise leave the rest of the row on the terminal
// default.
func (m Model) cardStatusBadge(renderer tideui.Renderer, profile int) string {
	p := m.pillPaletteFor(renderer)
	kind := m.connDotKindFor(profile)
	color := readableOn(connDotColor(renderer, kind), p.surface, dimMinContrast)
	dot := lipgloss.NewStyle().Background(p.surface).Foreground(color).Bold(true).Render(m.glyph(renderer, "●", "*"))
	word := lipgloss.NewStyle().Background(p.surface).Foreground(p.text).Render(" " + connDotWord(kind, m.reconnect != nil))
	return dot + word
}
