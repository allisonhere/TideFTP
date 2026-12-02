package ui

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/allisonhere/tideui"

	"tideftp/internal/session"
)

// Row counts of the single-column layout's body, so its height is fixed too:
// the editor with every row showing and a message. The list and the import
// picker are padded to the same, so switching between screens never resizes
// the panel.
const legacyEditorRows = splitBodyRows

// connectOverlayTitle names the editor for what it is editing.
func (m Model) connectOverlayTitle() string {
	switch {
	case m.connectForm.quick:
		return "quick connect"
	case m.connectForm.id == "":
		return "new connection"
	default:
		return "edit connection"
	}
}

// renderConnectOverlay draws the connection editor, or the identity-file
// browser that temporarily replaces it.
func (m Model) renderConnectOverlay(renderer tideui.Renderer) *tideui.Overlay {
	width := min(76, max(60, m.width-8))
	contentWidth := width - 4
	if m.connectIdentityBrowse {
		browser := m.renderFilePane(renderer, m.connectIdentityPane, contentWidth, connectIdentityBrowserHeight)
		rows := []string{
			renderer.Styles.DetailMeta.Width(contentWidth).Render("Choose identity file  " + m.connectIdentityPane.displayPath()),
			"",
			browser,
			"",
			renderer.RenderSoftHints(contentWidth,
				tideui.SoftHint{Key: "up/down", Label: "select"},
				tideui.SoftHint{Key: "enter", Label: "open/use"},
				tideui.SoftHint{Key: "backspace/..", Label: "up"},
				tideui.SoftHint{Key: "esc", Label: "form"}),
		}
		content := renderer.RenderSoftBody(width, strings.Join(rows, "\n"))
		overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "tideftp", Title: "choose identity file", Content: content, Width: width})
		return &overlay
	}

	if m.useSplit() {
		return m.renderManagerSplit(renderer)
	}

	rows := make([]string, 0, 20)
	rows = append(rows, renderer.Styles.DetailMeta.Width(contentWidth).Render("Status  "+m.connectionSummary()), "")
	rows = append(rows, m.connectFieldRows(renderer, contentWidth)...)
	rows = append(rows, m.connectMessageRows(renderer, contentWidth)...)

	footer := m.connectEditorFooter(renderer, contentWidth)
	// Fixed height, so the overlay does not jump as fields come and go.
	rows = append(padRows(rows, legacyEditorRows), "")
	rows = append(rows, padRows(footer, splitHintRows)...)

	content := renderer.RenderSoftBody(width, strings.Join(rows, "\n"))
	overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "tideftp", Title: m.connectOverlayTitle(), Content: content, Width: width})
	return &overlay
}

// connHostLabel is "user@host:port" with whatever parts are set.
func connHostLabel(t session.Target) string {
	label := t.Host
	if t.Port != 0 {
		label = net.JoinHostPort(t.Host, strconv.Itoa(t.Port))
	}
	if t.User != "" {
		label = t.User + "@" + label
	}
	return label
}

// connRowContent is what a list row says. compact is the narrow split-view
// list, which has room for the protocol and last-used time but not the host:
// the detail pane beside it shows the rest.
func (m Model) connRowContent(renderer tideui.Renderer, r connRow, compact bool, now time.Time) tideui.SoftRow {
	var row tideui.SoftRow
	switch r.kind {
	case connRowProfile:
		p := m.profiles[r.profile]
		row.Prefix = "  "
		if m.conn != nil && m.profileIndexOf(m.target) == r.profile {
			row.Prefix = m.glyph(renderer, "●", "*") + " "
		}
		row.Text = p.Label()
		parts := []string{p.Protocol}
		if !compact {
			parts = append(parts, connHostLabel(p))
		}
		if ago := formatAgo(p.LastUsed, now); ago != "" {
			parts = append(parts, ago)
		}
		row.Suffix = strings.Join(parts, " · ")
	case connRowQuick:
		row.Prefix = m.glyph(renderer, "→", ">") + " "
		row.Text = "Connect to " + r.quick.Protocol + "://" + connHostLabel(r.quick) + r.quick.StartPath
		row.Suffix = "not saved"
		if compact {
			row.Text = "Quick connect"
			row.Suffix = r.quick.Host
		}
	case connRowNew:
		row.Prefix = m.glyph(renderer, "＋", "+") + " "
		row.Text = "New connection…"
		row.Muted = true
	}
	return row
}

// renderConnectionsOverlay draws the connection manager: the search line, a
// window onto the rows, and the hints, or the ssh_config import picker when
// that is open.
func (m Model) renderConnectionsOverlay(renderer tideui.Renderer) *tideui.Overlay {
	width := min(76, max(56, m.width-8))
	contentWidth := width - 4
	if m.conns.imp != nil {
		return m.renderSSHImport(renderer, width)
	}
	if m.useSplit() {
		return m.renderManagerSplit(renderer)
	}

	rows := make([]string, 0, connVisibleRows+8)
	if m.conns.searching || m.conns.query != "" {
		line := "/ " + m.conns.query
		if m.conns.searching {
			line += "|"
		}
		rows = append(rows, renderer.Styles.DetailMeta.Width(contentWidth).Render(line))
	} else {
		rows = append(rows, renderer.Styles.DetailMeta.Width(contentWidth).Render("Press / to search · paste sftp://user@host/path to connect"))
	}
	rows = append(rows, "")

	list := m.connRows()
	profileRows := 0
	for _, r := range list {
		if r.kind == connRowProfile || r.kind == connRowQuick {
			profileRows++
		}
	}
	if profileRows == 0 && m.conns.query != "" {
		rows = append(rows, renderer.Styles.DetailMeta.Width(contentWidth).Render("No saved connection matches “"+m.conns.query+"”"), "")
	}

	cursor := min(max(m.conns.cursor, 0), len(list)-1)
	offset := scrollWindow(cursor, m.conns.offset, connVisibleRows, len(list))
	now := time.Now()
	for i := offset; i < min(len(list), offset+connVisibleRows); i++ {
		row := m.connRowContent(renderer, list[i], false, now)
		row.Selected = i == cursor
		row.Muted = row.Muted && !row.Selected
		rows = append(rows, renderer.RenderSoftRow(row, contentWidth))
	}
	if len(list) > connVisibleRows {
		rows = append(rows, renderer.Styles.DetailMeta.Width(contentWidth).Render(fmt.Sprintf("%d–%d of %d", offset+1, min(len(list), offset+connVisibleRows), len(list))))
	}

	var footer []string
	if m.conns.confirmDeleteID != "" {
		label := "this connection"
		if idx := m.profileIndexByID(m.conns.confirmDeleteID); idx >= 0 {
			label = m.profiles[idx].Label()
		}
		footer = []string{renderer.Styles.StatusError.Width(contentWidth).Render("Delete " + label + "?  enter deletes · any other key cancels")}
	} else {
		footer = m.connListHints(renderer, contentWidth)
	}
	rows = append(padRows(rows, legacyEditorRows), "")
	rows = append(rows, padRows(footer, splitHintRows)...)
	overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "tideftp", Title: "connections", Width: width, Content: renderer.RenderSoftBody(width, strings.Join(rows, "\n"))})
	return &overlay
}

// renderSSHImport draws the picker of hosts found in the ssh config.
func (m Model) renderSSHImport(renderer tideui.Renderer, width int) *tideui.Overlay {
	contentWidth := width - 4
	imp := m.conns.imp
	rows := []string{renderer.Styles.DetailMeta.Width(contentWidth).Render("Hosts in " + imp.path), ""}
	offset := scrollWindow(imp.cursor, imp.offset, connVisibleRows, len(imp.entries))
	for i := offset; i < min(len(imp.entries), offset+connVisibleRows); i++ {
		e := imp.entries[i]
		box := "[ ] "
		switch {
		case e.exists:
			box = "[-] "
		case e.selected:
			box = "[x] "
		}
		suffix := connHostLabel(e.target)
		if e.exists {
			suffix += " · saved"
		}
		rows = append(rows, renderer.RenderSoftRow(tideui.SoftRow{
			Prefix:   box,
			Text:     e.target.Name,
			Suffix:   suffix,
			Selected: i == imp.cursor,
			Muted:    e.exists,
		}, contentWidth))
	}
	if len(imp.entries) > connVisibleRows {
		rows = append(rows, renderer.Styles.DetailMeta.Width(contentWidth).Render(fmt.Sprintf("%d–%d of %d", offset+1, min(len(imp.entries), offset+connVisibleRows), len(imp.entries))))
	}
	rows = append(padRows(rows, legacyEditorRows), "")
	rows = append(rows, padRows([]string{m.pillHints(renderer, contentWidth,
		pillHint{key: "enter", label: "import", tone: toneGo},
		pillHint{key: "space", label: "toggle"},
		pillHint{key: "a", label: "all"},
		pillHint{key: "esc", label: "back", tone: toneStop})}, splitHintRows)...)
	overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "tideftp", Title: "import from ssh config", Width: width, Content: renderer.RenderSoftBody(width, strings.Join(rows, "\n"))})
	return &overlay
}
