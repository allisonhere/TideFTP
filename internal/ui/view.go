package ui

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/allisonhere/tideui"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"tideftp/internal/domain"
)

// An available update needs more visual weight than an ordinary success
// message. These fixed orange colors keep the alert legible even in themes
// whose positive color is a quiet green.
var (
	updateNoticeBackground = lipgloss.Color("#C2410C")
	updateNoticeForeground = lipgloss.Color("#FFF7ED")
	updateNoticeStyle      = lipgloss.NewStyle().
				Background(updateNoticeBackground).
				Foreground(updateNoticeForeground).
				Bold(true).
				Padding(0, 1)
)

func (m Model) View() string {
	if m.width <= 0 || m.height <= 0 {
		return ""
	}
	renderer := tideui.NewRenderer(m.theme, tideui.StyleOptions{Density: m.density, PaneCorners: tideui.RoundCorners, ModalShadow: m.shadow})
	topbar := m.renderTopbar(renderer)
	topHeight := m.topPaneHeight()
	bottomHeight := m.bottomPaneHeight()
	localWidth := max(20, int(float64(m.width)*m.fileSplit.Value()))
	remoteWidth := max(20, m.width-localWidth)

	// renderPane reserves 2 rows for its border and 1 for its title header,
	// so the content passed in must be sized to height-3 to fill exactly the
	// space actually visible inside the pane (see renderPane's bodyHeight).
	local := m.renderPane(renderer, m.paneTitle("Local", m.local), m.paneHint(m.local, m.local.displayPath()), m.renderFilePane(renderer, m.local, localWidth-2, topHeight-3), localWidth, topHeight, m.focus == focusLocal)
	remote := m.renderPane(renderer, m.paneTitle("Remote", m.remote), m.paneHint(m.remote, m.remotePaneHint()), m.renderRemotePane(renderer, remoteWidth-2, topHeight-3), remoteWidth, topHeight, m.focus == focusRemote)
	top := lipgloss.JoinHorizontal(lipgloss.Top, local, remote)

	bottomTitle := "Transfers"
	bottomHint := m.bottomPaneHint(time.Now())
	bottom := m.renderPane(renderer, bottomTitle, bottomHint, m.renderBottomPane(renderer, m.width-2, bottomHeight-3), m.width, bottomHeight, m.focus == focusQueue)
	main := lipgloss.JoinVertical(lipgloss.Left, top, bottom)
	status := m.renderStatus(renderer)
	view := lipgloss.JoinVertical(lipgloss.Left, topbar, main, status)

	if overlay := m.renderOverlay(renderer); overlay != nil && overlay.Visible {
		view = renderer.OverlayModal(view, overlay.Content, m.width, m.height)
	}
	return clampView(view, m.width, m.height, renderer.Styles.Theme.Bg)
}

// connectionSummary is the topbar's account of the remote side.
func (m Model) connectionSummary() string {
	if m.reconnect != nil {
		return fmt.Sprintf("reconnecting %s · attempt %d/%d", m.target.Label(), m.reconnect.attempt+1, len(reconnectDelays))
	}
	switch m.state {
	case connConnecting:
		return "connecting to " + m.target.Label() + "…"
	case connConnected:
		return m.target.Label() + "  " + m.target.Address()
	case connFailed:
		if m.connErr != nil {
			return "disconnected — " + m.connErr.Error()
		}
		return "disconnected"
	default:
		return "not connected — press c"
	}
}

// paneHint is the text shown at the right of a file pane's header. While a
// filter is set or being typed it shows the query and the match count,
// which matters more in that moment than the path; otherwise it falls back
// to whatever the caller would normally show there (the directory path, or
// the connection state for a disconnected remote pane).
func (m Model) paneHint(pane filePane, fallback string) string {
	if !pane.filterActive() {
		return fallback
	}
	query := pane.filter
	if pane.filtering {
		query += "_"
	}
	if query == "" {
		query = "…"
	}
	shown, total := pane.filterCounts()
	return fmt.Sprintf("filter: %s  %d/%d", query, shown, total)
}

// remotePaneHint is what the remote pane header shows to the right of its
// title: a directory when there is one, otherwise the connection state.
func (m Model) remotePaneHint() string {
	if m.connected() || m.remote.loading {
		return m.remote.displayPath()
	}
	return m.state.String()
}

// fitRow renders text as exactly one row of the given width. Every row in the
// panes is laid out at a fixed width, and anything longer wraps onto a second
// line, pushing everything below it down — which is how a click lands on the
// wrong entry, and how the bottom pane's row count stops matching what it
// draws. Truncating is the fix; firstLine is the backstop.
func fitRow(style lipgloss.Style, width int, text string) string {
	return firstLine(style.Width(width).Render(short(text, width)))
}

// firstLine guards against a style wrapping content onto a second row, which
// would push every row below it down and break the mouse row mapping.
func firstLine(value string) string {
	if index := strings.IndexByte(value, '\n'); index >= 0 {
		return value[:index]
	}
	return value
}

// paneTitle appends a spinner-free loading marker while a listing is in
// flight. It stays in the title rather than replacing the body so the pane's
// current contents remain readable and usable during a slow listing.
func (m Model) paneTitle(title string, pane filePane) string {
	if marker := m.sortMarker(pane); marker != "" {
		title += "  " + marker
	}
	if pane.loading {
		title += " " + m.glyphPlain("…", "...")
	}
	return title
}

func (m Model) renderTopbar(renderer tideui.Renderer) string {
	left := renderer.Styles.StatusNotice.Render(" TideFTP ")
	conn := renderer.Styles.StatusBar.Render(" " + m.connectionSummary() + " ")
	right := fmt.Sprintf(" %d queued  %s  split %.0f/%.0f ", countStatus(m.transfers, domain.Queued), m.theme.Name, m.fileSplit.Value()*100, (1-m.fileSplit.Value())*100)
	// Prepended, so that when align has to truncate the right side it is the
	// split readout that goes and the update notice that survives.
	if notice := m.updateNoticeText(); notice != "" {
		right = updateNoticeStyle.Render(notice) + right
	}
	// The StatusBar style pads one column on each side, so the line it is
	// given must be m.width-2. Laying out against m.width made the topbar
	// wrap onto a second row, which shifted every row below it.
	// The connection dot is the last thing on the line, in the corner. It is
	// laid out apart from the rest, with its width reserved, so that a narrow
	// terminal trims the readouts and never the dot.
	//
	// The bar's own right padding is dropped as well: it would be the one
	// column past the dot painted with the bar fill, in a different shade from
	// the dot's. The dot carries that last column itself (see connectionDot),
	// so the corner is one background.
	dot := m.connectionDot(renderer, time.Now())
	dotWidth := lipgloss.Width(dot)
	return renderer.Styles.StatusBar.PaddingRight(0).Width(m.width).Render(align(left+conn, right, m.width-1-dotWidth) + dot)
}

// connectionDot is the colored dot in the top bar's upper right corner: green
// while connected, yellow while connecting or reconnecting, red once a
// connection has failed or dropped, and dim when there is none. The same
// colors the connection manager's result pills use, so they mean the same
// thing everywhere.
func (m Model) connectionDot(renderer tideui.Renderer, now time.Time) string {
	kind := m.connDotKind()
	glyph := m.glyph(renderer, "●", "*")
	color := connDotColor(renderer, kind)
	bar := renderer.Styles.Theme.StatusBar
	// While files are moving the dot becomes an arrow for the direction, in a
	// green that pulses, so what is moving shows without opening the queue.
	// Only a healthy connection does this: reconnecting or failed keep their
	// own colors, since that matters more than the traffic.
	if kind == dotUp {
		if up, down := m.activeDirections(); up || down {
			switch {
			case up && down:
				glyph = m.glyph(renderer, "⇅", "=")
			case up:
				glyph = m.glyph(renderer, "▲", "^")
			default:
				glyph = m.glyph(renderer, "▼", "v")
			}
			color = transferPulse(bar, now)
		}
	}
	color = readableOn(color, bar, dimMinContrast)
	// No background of its own: the dot takes whatever the text just to its
	// left sits on. The bar's readouts lose the StatusBar fill after the
	// styled segments before them, so painting the dot with it would leave a
	// patch of a different shade at the corner.
	style := lipgloss.NewStyle().Foreground(color).Bold(true)
	return style.Render(" " + glyph + " ")
}

// activeDirections reports whether anything is uploading, and whether
// anything is downloading, right now.
func (m Model) activeDirections() (up, down bool) {
	for _, t := range m.transfers {
		if t.Status != domain.Active {
			continue
		}
		switch t.Direction {
		case domain.Upload:
			up = true
		case domain.Download:
			down = true
		}
	}
	return up, down
}

// transferPulsePeriod is one full breath of the transfer arrow. The stats
// sampler repaints the screen every quarter second while connected, so this
// moves through a handful of steps with no timer of its own.
const transferPulsePeriod = 1600 * time.Millisecond

// transferPulse is the arrow's green at now: a smooth swell between a deeper
// and a brighter shade, chosen for the bar behind it (deep and bright on a
// dark bar, darker still on a light one).
func transferPulse(bar lipgloss.Color, now time.Time) lipgloss.Color {
	lo, hi := lipgloss.Color("#2E8B57"), pillGreenFill
	if !isDarkColor(bar) {
		lo, hi = lipgloss.Color("#1A5E33"), lipgloss.Color("#2E8B57")
	}
	phase := float64(now.UnixMilli()%transferPulsePeriod.Milliseconds()) / float64(transferPulsePeriod.Milliseconds())
	return mixColors(lo, hi, 0.5-0.5*math.Cos(2*math.Pi*phase))
}

// connDotKind is where a connection stands, as a dot sees it.
type connDotKind int

const (
	dotIdle connDotKind = iota // no connection
	dotBusy                    // connecting or reconnecting
	dotUp                      // connected
	dotDown                    // failed or dropped
)

// connDotKind is the state of the connection as a whole.
func (m Model) connDotKind() connDotKind {
	switch {
	case m.reconnect != nil || m.state == connConnecting:
		return dotBusy
	case m.state == connConnected:
		return dotUp
	case m.state == connFailed:
		return dotDown
	default:
		return dotIdle
	}
}

// connDotKindFor is the state of the connection as it concerns one saved
// profile: the connection's state if that profile is the one in play,
// otherwise idle. Both the top bar's dot and the connection dialog's use the
// same colors, so a color means the same thing in each.
func (m Model) connDotKindFor(profile int) connDotKind {
	if m.state == connDisconnected || m.profileIndexOf(m.target) != profile {
		return dotIdle
	}
	return m.connDotKind()
}

// connDotColor is the dot's color for a state; idle is the theme's dim color.
func connDotColor(renderer tideui.Renderer, kind connDotKind) lipgloss.Color {
	switch kind {
	case dotBusy:
		return pillYellowFill
	case dotUp:
		return pillGreenFill
	case dotDown:
		return pillRedFill
	default:
		return renderer.Styles.Theme.Dimmed
	}
}

// connDotWord is what a state is called next to its dot.
func connDotWord(kind connDotKind, reconnecting bool) string {
	switch kind {
	case dotBusy:
		if reconnecting {
			return "reconnecting"
		}
		return "connecting"
	case dotUp:
		return "connected"
	case dotDown:
		return "failed"
	default:
		return "not connected"
	}
}

func (m Model) renderStatus(renderer tideui.Renderer) string {
	leftStyle := renderer.Styles.StatusSuccess
	if m.statusErr {
		leftStyle = renderer.Styles.StatusError
	}
	left := leftStyle.Render(" " + m.status + " ")
	right := "tab pane  enter open  space select  u upload  d download  c connect  t theme  shift+arrows resize  ? help  q quit"
	return renderer.Styles.StatusBar.Width(m.width).Render(align(left, right, m.width-statusBarPadding))
}

func (m Model) renderPane(renderer tideui.Renderer, title, hint, content string, width, height int, focused bool) string {
	width, height = max(1, width), max(1, height)
	headerStyle := renderer.Styles.PaneHeaderInactive
	if focused {
		headerStyle = renderer.Styles.PaneHeaderActive
	}
	innerW := max(1, width-2)
	innerH := max(1, height-2)
	header := headerStyle.Width(innerW).Render(align(title, hint, innerW))
	header = firstLine(header)
	bodyHeight := max(0, innerH-1)
	body := clampView(content, innerW, bodyHeight, renderer.Styles.Theme.Bg)
	frame := renderer.Styles.PaneFrame(focused, "").Width(innerW).Height(innerH)
	return frame.Render(lipgloss.JoinVertical(lipgloss.Left, header, body))
}

func (m Model) renderFilePane(renderer tideui.Renderer, pane filePane, width, height int) string {
	width, height = max(1, width), max(1, height)
	rows := make([]string, 0, len(pane.entries)+1)
	rows = append(rows, fitRow(renderer.Styles.DetailMeta, width, "mode        size        modified        name"))
	visible := max(0, height-1)
	// Render from a local offset: pane is a copy, so writing back to
	// pane.offset here would be silently discarded. clampCursors owns the
	// model's offset; this only guards against a stale one.
	offset := max(0, min(pane.offset, max(0, len(pane.entries)-visible)))
	for index := offset; index < len(pane.entries) && len(rows) < height; index++ {
		entry := pane.entries[index]
		rows = append(rows, m.renderEntryRow(renderer, entry, index == pane.cursor, pane.selected[entry.Name], width, pane.matchPositions(entry.Name)))
	}
	if shown, _ := pane.filterCounts(); shown == 0 {
		label := "empty"
		switch {
		case pane.loading:
			label = "loading…"
		case strings.TrimSpace(pane.filter) != "":
			label = "no matches for " + strings.TrimSpace(pane.filter)
		}
		rows = append(rows, fitRow(renderer.Styles.DetailMeta, width, label))
	}
	return strings.Join(rows, "\n")
}

// renderRemotePane draws the remote listing, or an explanation of why there
// isn't one. A disconnected pane is not an empty directory and must not look
// like one.
func (m Model) renderRemotePane(renderer tideui.Renderer, width, height int) string {
	if m.connected() || m.remote.loading {
		return m.renderFilePane(renderer, m.remote, width, height)
	}
	lines := []string{""}
	switch m.state {
	case connConnecting:
		lines = append(lines, renderer.Styles.DetailTitle.Render("  Connecting to "+m.target.Label()+"…"))
	case connFailed:
		lines = append(lines, renderer.Styles.DetailTitle.Render("  Not connected"))
		if m.connErr != nil {
			// The pane background, not the status bar's: a status-bar chip
			// dropped into the middle of a pane brings its own colours with it.
			bg := renderer.Styles.Theme.Bg
			lines = append(lines, "", segment(bg, readableOn(renderer.Styles.Theme.Error, bg, textMinContrast), "  "+short(m.connErr.Error(), max(1, width-4))))
		}
		lines = append(lines, "", renderer.Styles.DetailMeta.Render("  Press c to pick a server and try again."))
	default:
		lines = append(lines, renderer.Styles.DetailTitle.Render("  Not connected"))
		lines = append(lines, "", renderer.Styles.DetailMeta.Render("  Press c to pick a server."))
	}
	return strings.Join(lines, "\n")
}

func (m Model) renderBottomPane(renderer tideui.Renderer, width, height int) string {
	width, height = max(1, width), max(1, height)
	rows := []string{m.renderBottomTabs(renderer, width)}
	// Long-running tree work is pinned under the tab bar rather than living in
	// one tab, so it stays visible wherever the user is looking. It takes its
	// rows out of the height the tab content gets — bottomVisibleRows subtracts
	// the same counts, keeping scroll arithmetic and rendering aligned.
	pinned := m.renderDeleteRows(renderer, width)
	pinned = append(pinned, m.renderQueueProgressRows(renderer, width)...)
	pinned = append(pinned, m.renderActiveProgressRows(renderer, width)...)
	pinned = append(pinned, m.renderConnectivityBannerRows(renderer, width)...)
	rows = append(rows, pinned...)
	height = max(1, height-len(pinned))
	switch m.bottomTab {
	case tabLog:
		visible := height - 1
		start := min(m.bottomOffset, max(0, len(m.logs)-visible))
		end := min(len(m.logs), start+visible)
		for i := start; i < end; i++ {
			rows = append(rows, fitRow(renderer.Styles.DetailBody, width, m.logs[i]))
		}
	case tabStats:
		rows = append(rows, m.renderStatsTab(renderer, width, height-1)...)
	default:
		rows = append(rows, m.renderTransferRows(renderer, width, height-1)...)
	}
	if len(rows) == 1+len(pinned) {
		rows = append(rows, fitRow(renderer.Styles.DetailMeta, width, "no rows yet"))
	}
	return strings.Join(rows, "\n")
}

// renderTransferRows draws the current tab's rows starting at bottomOffset,
// highlighting bottomCursor's row when the queue pane has focus — the same
// windowing filePane rendering does over cursor/offset, but over
// bottomTabTransfers() instead of a filePane's entries.
func (m Model) renderTransferRows(renderer tideui.Renderer, width, limit int) []string {
	all := m.bottomTabTransfers()
	rows := make([]string, 0, limit)
	end := min(len(all), m.bottomOffset+limit)
	// One clock reading for the whole batch, so two rows rendered in the same
	// frame cannot disagree about what time it is.
	now := time.Now()
	for i := m.bottomOffset; i < end; i++ {
		cursor := m.focus == focusQueue && i == m.bottomCursor
		rows = append(rows, m.renderTransferRow(renderer, all[i], cursor, width, now))
	}
	return rows
}

// queueProgressRows keeps the full currently pending batch above the live
// meter: queued files count toward the denominator even before a worker has
// started them, so this answers how far the whole request has progressed.
func (m Model) queueProgressRows() int {
	if m.bottomTab != tabQueue || !m.queueBusy() {
		return 0
	}
	return 1
}

func (m Model) renderQueueProgressRows(renderer tideui.Renderer, width int) []string {
	if m.queueProgressRows() == 0 {
		return nil
	}
	var queued, unknown int
	var done, total int64
	for _, transfer := range m.queueBatchTransfers() {
		if transfer.Status != domain.Queued && transfer.Status != domain.Active && transfer.Status != domain.Done && transfer.Status != domain.Failed && transfer.Status != domain.Canceled {
			continue
		}
		queued++
		done += transfer.BytesDone
		if transfer.BytesTotal > 0 {
			total += transfer.BytesTotal
		} else {
			unknown++
		}
	}
	return m.renderProgressMeter(renderer, width, "Queue", queued, unknown, done, total)
}

func (m Model) queueBatchTransfers() []domain.Transfer {
	if !m.queueBatchActive {
		return m.bottomTabTransfers()
	}
	batch := make([]domain.Transfer, 0, len(m.transfers))
	for _, transfer := range m.transfers {
		if transfer.ID >= m.queueBatchStartID {
			batch = append(batch, transfer)
		}
	}
	return batch
}

// activeProgressRows keeps the answer to "how far are the files currently in
// flight?" directly below the full Queue meter. Individual rows retain their
// own bars; this is the truthful aggregate rather than a decorative activity
// graph.
func (m Model) activeProgressRows() int {
	if m.bottomTab != tabQueue {
		return 0
	}
	for _, transfer := range m.transfers {
		if transfer.Status == domain.Active {
			return 1
		}
	}
	return 0
}

func (m Model) renderActiveProgressRows(renderer tideui.Renderer, width int) []string {
	if m.activeProgressRows() == 0 {
		return nil
	}
	var active, unknown int
	var done, total int64
	for _, transfer := range m.transfers {
		if transfer.Status != domain.Active {
			continue
		}
		active++
		done += transfer.BytesDone
		if transfer.BytesTotal > 0 {
			total += transfer.BytesTotal
		} else {
			unknown++
		}
	}

	return m.renderProgressMeter(renderer, width, "Active", active, unknown, done, total)
}

func (m Model) renderProgressMeter(renderer tideui.Renderer, width int, name string, count, unknown int, done, total int64) []string {
	bg, fg := rowSurface(renderer, renderer.Styles.DetailBody)
	label := fmt.Sprintf(" %s %d · %s / %s", name, count, formatSize(done), formatSize(total))
	if unknown > 0 {
		label = fmt.Sprintf(" %s %d · %s moved · %d size unknown", name, count, formatSize(done), unknown)
	}
	barWidth := min(30, max(4, width-lipgloss.Width(label)-10))
	filled := 0
	if total > 0 {
		filled = min(barWidth, max(0, int(float64(done)/float64(total)*float64(barWidth))))
	}
	full, empty := m.glyph(renderer, "▰", "="), m.glyph(renderer, "▱", "-")
	if total == 0 {
		empty = m.glyph(renderer, "·", ".")
	}
	bar := segment(bg, renderer.Styles.Theme.BorderFocus, strings.Repeat(full, filled)) +
		segment(bg, renderer.Styles.Theme.Dimmed, strings.Repeat(empty, barWidth-filled))
	percent := "  —"
	if total > 0 {
		percent = fmt.Sprintf(" %3.0f%%", float64(done)/float64(total)*100)
	}
	return []string{clampView(segment(bg, fg, " ")+bar+segment(bg, fg, percent+label), width, 1, bg)}
}

// rowSurface resolves the background/foreground pair a row style paints,
// falling back to the theme's base colors if a style leaves either unset.
func rowSurface(renderer tideui.Renderer, style lipgloss.Style) (bg, fg lipgloss.Color) {
	bg, _ = style.GetBackground().(lipgloss.Color)
	fg, _ = style.GetForeground().(lipgloss.Color)
	if bg == "" {
		bg = renderer.Styles.Theme.Bg
	}
	if fg == "" {
		fg = renderer.Styles.Theme.Fg
	}
	return bg, fg
}

// segment renders text with an explicit background on every span so that
// concatenating differently-colored segments never lets one segment's
// trailing reset code erase the row's background for the segments after it.
func segment(bg, color lipgloss.Color, text string) string {
	return lipgloss.NewStyle().Background(bg).Foreground(color).Render(text)
}

// glyph returns unicodeGlyph unless icons are turned off or the active theme
// is ASCII-only (e.g. vt52), in which case it falls back to asciiGlyph.
func (m Model) glyph(renderer tideui.Renderer, unicodeGlyph, asciiGlyph string) string {
	if !m.showIcons || renderer.Styles.PlainUI {
		return asciiGlyph
	}
	return unicodeGlyph
}

// glyphPlain is glyph for callers that have no renderer to hand; it consults
// the icon toggle and the active theme's ASCII flag directly.
func (m Model) glyphPlain(unicodeGlyph, asciiGlyph string) string {
	if !m.showIcons || m.theme.UsesASCII() {
		return asciiGlyph
	}
	return unicodeGlyph
}

func (m Model) entryIcon(renderer tideui.Renderer, entry domain.Entry) string {
	switch entry.Kind {
	case domain.EntryDir:
		return m.glyph(renderer, "▸", ">")
	case domain.EntrySymlink:
		return m.glyph(renderer, "↪", "~")
	default:
		return " "
	}
}

// entryPalette resolves the colours one file row is painted with. Every
// foreground is checked against the row's own background, which selection and
// marking both change; a colour that fails the check gives way to plain black
// or white, because a readable row matters more than a decorative one.
func entryPalette(renderer tideui.Renderer, entry domain.Entry, cursor, marked bool) (bg, fg, name lipgloss.Color) {
	base := renderer.Styles.Item
	switch {
	case cursor:
		base = renderer.Styles.ItemSelected
	case marked:
		base = lipgloss.NewStyle().Background(renderer.Styles.Theme.Selected).Foreground(renderer.Styles.Theme.Fg)
	case entry.Hidden:
		base = renderer.Styles.ItemMuted
	}
	bg, fg = rowSurface(renderer, base)

	// Hidden entries are meant to read as secondary, so they keep tideui's
	// lower floor for muted text rather than being forced to full contrast.
	floor := textMinContrast
	if entry.Hidden && !cursor && !marked {
		floor = dimMinContrast
	}
	fg = readableOn(fg, bg, floor)

	name = fg
	if !entry.Hidden {
		switch entry.Kind {
		case domain.EntryDir:
			name = readableOn(renderer.Styles.Theme.BorderFocus, bg, textMinContrast)
		case domain.EntrySymlink:
			name = readableOn(renderer.Styles.Theme.Unread, bg, textMinContrast)
		}
	}
	return bg, fg, name
}

// renderEntryRow draws one file row. hits are the rune indexes of the name a
// fuzzy filter matched, drawn bold and underlined; nil leaves the name plain.
func (m Model) renderEntryRow(renderer tideui.Renderer, entry domain.Entry, cursor, marked bool, width int, hits []int) string {
	bg, fg, nameColor := entryPalette(renderer, entry, cursor, marked)

	mark := "  "
	if marked {
		mark = m.glyph(renderer, "✔", "*") + " "
	}
	size := formatSize(entry.Size)
	if entry.IsDir() {
		size = "<DIR>"
	}
	meta := fmt.Sprintf("%-10s %9s  %-12s ", short(entry.Mode, 10), size, entry.Modified.Format("Jan 02 15:04"))

	content := segment(bg, fg, mark) +
		segment(bg, nameColor, m.entryIcon(renderer, entry)+" ") +
		segment(bg, fg, meta) +
		highlightedName(bg, nameColor, entry.Name, hits)
	return clampView(content, width, 1, bg)
}

// highlightedName renders name in color, with the runes at the ascending
// indexes in hits bold and underlined. It keeps the row's colors, so the
// emphasis can never fall below the contrast entryPalette already ensured.
func highlightedName(bg, color lipgloss.Color, name string, hits []int) string {
	if len(hits) == 0 {
		return segment(bg, color, name)
	}
	plain := lipgloss.NewStyle().Background(bg).Foreground(color)
	marked := plain.Bold(true).Underline(true)
	var out strings.Builder
	runes := []rune(name)
	hit := make([]bool, len(runes))
	for _, i := range hits {
		if i >= 0 && i < len(hit) {
			hit[i] = true
		}
	}
	for start := 0; start < len(runes); {
		runHit := hit[start]
		end := start + 1
		for end < len(runes) && hit[end] == runHit {
			end++
		}
		style := plain
		if runHit {
			style = marked
		}
		out.WriteString(style.Render(string(runes[start:end])))
		start = end
	}
	return out.String()
}

// transferPalette resolves the colours one transfer row is painted with, on
// the same terms as entryPalette: every foreground checked against the row's
// own background.
func transferPalette(renderer tideui.Renderer, status domain.TransferStatus, cursor bool) (bg, fg, accent lipgloss.Color) {
	base := renderer.Styles.Item
	switch {
	case cursor:
		base = renderer.Styles.ItemSelected
	case status == domain.Done:
		base = renderer.Styles.ItemMuted
	}
	bg, fg = rowSurface(renderer, base)

	floor := textMinContrast
	dimFloor := dimMinContrast
	if cursor {
		// The cursor row's background is much brighter than a plain row's;
		// an accent picked to merely clear the dim floor against a plain
		// background can fail outright against the selected one.
		floor = textMinContrast
		dimFloor = textMinContrast
	} else if status == domain.Done {
		floor = dimMinContrast
	}
	fg = readableOn(fg, bg, floor)

	accent = fg
	switch status {
	case domain.Active:
		accent = readableOn(renderer.Styles.Theme.BorderFocus, bg, textMinContrast)
	case domain.Done:
		accent = readableOn(renderer.Styles.Theme.Unread, bg, dimFloor)
	case domain.Failed, domain.Canceled:
		accent = readableOn(renderer.Styles.Theme.Error, bg, textMinContrast)
	case domain.Queued:
		accent = readableOn(renderer.Styles.Theme.Dimmed, bg, dimFloor)
	}
	return bg, fg, accent
}

func (m Model) renderTransferRow(renderer tideui.Renderer, transfer domain.Transfer, cursor bool, width int, now time.Time) string {
	bg, fg, statusColor := transferPalette(renderer, transfer.Status, cursor)

	statusIcon := " "
	switch transfer.Status {
	case domain.Done:
		statusIcon = m.glyph(renderer, "✓", "+")
	case domain.Failed:
		statusIcon = m.glyph(renderer, "✗", "x")
	case domain.Canceled:
		statusIcon = m.glyph(renderer, "⊘", "-")
	}

	dir := m.glyph(renderer, "↑", "^")
	if transfer.Direction == domain.Download {
		dir = m.glyph(renderer, "↓", "v")
	}
	const barWidth = 18
	progress := min(max(transfer.Progress(), 0), 1)
	filled := int(progress * float64(barWidth))
	filledCell := m.glyph(renderer, "▰", "=")
	emptyCell := m.glyph(renderer, "▱", "-")
	if transfer.BytesTotal <= 0 {
		emptyCell = m.glyph(renderer, "·", ".")
	}
	// A segmented meter reads as intentional progress rather than an ASCII
	// placeholder, while the paired text percentage keeps it understandable
	// in monochrome and reduced-Unicode terminals.
	bar := segment(bg, statusColor, strings.Repeat(filledCell, filled)) +
		segment(bg, renderer.Styles.Theme.Dimmed, strings.Repeat(emptyCell, max(0, barWidth-filled)))

	// The right-hand meta is built first so the path can be truncated to
	// whatever is actually left over. It is not a fixed width — a running
	// transfer carries a throughput and an ETA that a queued one does not —
	// so sizing the path against a constant would either waste columns or
	// let the two halves collide.
	meta := fmt.Sprintf("%s %3.0f%% %s", statusIcon, transfer.Progress()*100, transferMetaLabel(transfer, now))
	right := segment(bg, statusColor, meta)
	// Direction marker, spacing, meter, and the gap before the path.
	const rowChrome = 2 + barWidth + 2
	name := short(transfer.Source+" -> "+transfer.Destination, max(12, width-rowChrome-lipgloss.Width(meta)))

	left := segment(bg, statusColor, dir+" ") + bar + segment(bg, fg, "  "+name)
	gap := max(1, width-lipgloss.Width(left)-lipgloss.Width(right))
	content := left + segment(bg, fg, strings.Repeat(" ", gap)) + right
	return clampView(content, width, 1, bg)
}

// renderPreviewRows draws one window of the preview. A hexdump is plain text
// on the panel's own surface; the text view paints each span its role's
// colour (see highlight.go), always over that same background — a syntax
// colour is a foreground here and never a surface of its own, so a preview
// still looks like part of the panel it is in.
func (m Model) renderPreviewRows(renderer tideui.Renderer, offset, visible, width int) []string {
	preview := m.preview
	bg, fg := rowSurface(renderer, renderer.Styles.DetailBody)
	dimmed, errColor := renderer.Styles.Theme.Dimmed, renderer.Styles.Theme.Error

	if preview.hex {
		lines := preview.lines(width)
		rows := make([]string, 0, visible)
		for _, line := range lines[min(offset, len(lines)):min(len(lines), offset+visible)] {
			rows = append(rows, clampView(segment(bg, fg, line), width, 1, bg))
		}
		return rows
	}

	rows := make([]string, 0, visible)
	end := min(len(preview.spans), offset+visible)
	for i := min(offset, len(preview.spans)); i < end; i++ {
		var line strings.Builder
		for _, span := range preview.spans[i] {
			line.WriteString(segment(bg, roleColor(fg, dimmed, errColor, span.role, bg), span.text))
		}
		// clampView truncates ANSI-aware and pads the rest with the panel's
		// background, so a short line does not leave the theme's own
		// background showing through the gap.
		rows = append(rows, clampView(line.String(), width, 1, bg))
	}
	return rows
}

func (m Model) renderBottomTabs(renderer tideui.Renderer, width int) string {
	labels := []string{fmt.Sprintf("1 Queue (%dx)", m.maxParallel), "2 Failed", "3 History", "4 Log", "5 Stats"}
	parts := make([]string, 0, len(labels))
	for index, label := range labels {
		style := renderer.Styles.DetailMeta
		if bottomTab(index) == m.bottomTab {
			style = renderer.Styles.DetailTitle
		}
		parts = append(parts, style.Render(" "+label+" "))
	}
	return fitRow(renderer.Styles.DetailBody, width, strings.Join(parts, " "))
}

func (m Model) renderOverlay(renderer tideui.Renderer) *tideui.Overlay {
	switch m.overlay {
	case overlayHelp:
		keyRow := func(key, label string) string {
			return renderer.RenderSoftRow(tideui.SoftRow{Text: key, Suffix: label}, 64)
		}
		query := m.helpQuery
		if query == "" {
			query = "|"
		} else {
			query += "|"
		}
		entries := helpDisplayRows(m.filteredHelpEntries())
		visible := m.helpVisibleRows()
		offset := min(max(0, m.helpOffset), max(0, len(entries)-visible))
		content := []string{
			renderer.Styles.DetailTitle.Render("Keyboard"),
			renderer.Styles.DetailMeta.Width(64).Render("Search  " + query),
			"",
		}
		if len(entries) == 0 {
			content = append(content, renderer.Styles.DetailMeta.Width(64).Render("No matching help"))
		} else {
			end := min(len(entries), offset+visible)
			for _, row := range entries[offset:end] {
				switch {
				case row.section == "" && row.key == "":
					content = append(content, "")
				case row.key == "":
					content = append(content, renderer.Styles.DetailMeta.Render(row.section))
				default:
					content = append(content, keyRow(row.key, row.label))
				}
			}
		}
		scroll := fmt.Sprintf("%d-%d/%d", min(len(entries), offset+1), min(len(entries), offset+visible), len(entries))
		if len(entries) == 0 {
			scroll = "0/0"
		}
		content = append(content, "",
			renderer.Styles.DetailMeta.Width(64).Render("Rows  "+scroll),
			renderer.RenderSoftHints(64,
				tideui.SoftHint{Key: "type", Label: "search"},
				tideui.SoftHint{Key: "up/down", Label: "scroll"},
				tideui.SoftHint{Key: "ctrl+u", Label: "clear"},
				tideui.SoftHint{Key: "esc", Label: "close"}))
		overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "tideftp", Title: "help", Width: 70, Content: renderer.RenderSoftBody(70, strings.Join(content, "\n"))})
		return &overlay
	case overlayConnect:
		return m.renderConnectOverlay(renderer)
	case overlayConflict:
		if m.preflight == nil {
			return nil
		}
		scan := m.preflight
		idx := scan.currentConflictIndex()
		if idx < 0 {
			return nil
		}
		current := scan.files[idx]
		summary := fmt.Sprintf("file %d of %d: %s — %s here, %s at destination",
			scan.resolvedConflictCount()+1, scan.conflictCount(), current.name, formatSize(current.size), formatSize(current.conflict.Size))
		rows := make([]string, 0, int(conflictPolicyCount)+4)
		rows = append(rows, renderer.Styles.DetailBody.Width(68).Render(summary), "")
		for p := conflictPolicy(0); p < conflictPolicyCount; p++ {
			rows = append(rows, renderer.RenderSoftRow(tideui.SoftRow{Text: conflictPolicyLabel(p), Selected: int(p) == scan.cursor}, 68))
		}
		rows = append(rows, "", renderer.RenderSoftHints(68,
			tideui.SoftHint{Key: "↑↓", Label: "select"},
			tideui.SoftHint{Key: "enter", Label: "this file"},
			tideui.SoftHint{Key: "a", Label: "all"},
			tideui.SoftHint{Key: "s", Label: "all+remember"},
			tideui.SoftHint{Key: "esc", Label: "cancel"}))
		overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "tideftp", Title: "file exists", Width: 74, Content: renderer.RenderSoftBody(74, strings.Join(rows, "\n"))})
		return &overlay
	case overlayTheme:
		overlay := m.themePicker.SoftModal(renderer, 42, m.height, "tideftp")
		return &overlay
	case overlayPreflight:
		if m.preflight == nil {
			return nil
		}
		scan := m.preflight
		dir := "upload"
		if scan.direction == domain.Download {
			dir = "download"
		}
		summary := fmt.Sprintf("%s %d file(s) across %d folder(s), %s total", dir, len(scan.files), scan.folders, formatSize(scan.totalBytes))
		if scan.truncated {
			summary += " (stopped early — more than that were found)"
		}
		rows := []string{
			renderer.Styles.DetailBody.Width(64).Render(summary),
			"",
			renderer.RenderSoftHints(64, tideui.SoftHint{Key: "enter", Label: "queue"}, tideui.SoftHint{Key: "esc", Label: "cancel"}),
		}
		overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "tideftp", Title: "queue folder", Width: 70, Content: renderer.RenderSoftBody(70, strings.Join(rows, "\n"))})
		return &overlay
	case overlayScanning:
		activity := m.scanActivity
		if activity == nil {
			return nil
		}
		width := min(70, max(42, m.width-8))
		contentWidth := width - 4
		spinner := m.glyph(renderer,
			deleteSpinnerFrames[activity.frame%len(deleteSpinnerFrames)],
			deleteSpinnerASCII[activity.frame%len(deleteSpinnerASCII)])
		counts := fmt.Sprintf("%d files · %d folders", activity.files, activity.folders)
		if activity.bytes > 0 {
			counts += " · " + formatSize(activity.bytes)
		}
		current := activity.current
		if current == "" {
			current = "Inspecting folders before it is safe to continue"
		}
		rows := []string{
			renderer.Styles.DetailBody.Width(contentWidth).Render(spinner + " " + activity.phase + "…"),
			renderer.Styles.DetailBody.Width(contentWidth).Render(counts),
			renderer.Styles.DetailMeta.Width(contentWidth).Render(short(current, contentWidth)),
			"",
			renderer.RenderSoftHints(contentWidth, tideui.SoftHint{Key: "esc", Label: "cancel"}, tideui.SoftHint{Key: "working", Label: scanElapsed(activity.startedAt)}),
		}
		overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "tideftp", Title: activity.title, Width: width, Content: renderer.RenderSoftBody(width, strings.Join(rows, "\n"))})
		return &overlay
	case overlaySync:
		if m.sync == nil {
			return nil
		}
		plan := m.sync
		w := 66
		rows := []string{
			renderer.Styles.DetailBody.Width(w).Render(syncDirectionLabel(plan.direction)),
			renderer.Styles.DetailMeta.Width(w).Render(short(plan.srcRoot+"  →  "+plan.dstRoot, w)),
			"",
			renderer.Styles.DetailBody.Width(w).Render(fmt.Sprintf("%4d new       %10s", plan.newCount(), formatSize(plan.totalBytes))),
			renderer.Styles.DetailBody.Width(w).Render(fmt.Sprintf("%4d updated", plan.updateCount())),
			renderer.Styles.DetailMeta.Width(w).Render(fmt.Sprintf("%4d unchanged", plan.identical)),
		}
		if len(plan.prunePaths) > 0 {
			state := "OFF — extras kept"
			if plan.prune {
				state = "ON — extras deleted"
			}
			rows = append(rows,
				"",
				renderer.Styles.DetailBody.Width(w).Render(fmt.Sprintf("%4d extra file(s), %d dir(s)   %s",
					plan.pruneFileCount(), plan.pruneDirCount(), formatSize(plan.pruneBytes))),
				renderer.Styles.DetailMeta.Width(w).Render("prune: "+state),
			)
		}
		if plan.truncated {
			rows = append(rows, "", renderer.Styles.DetailMeta.Width(w).Render("stopped early — more changes than shown"))
		}
		hints := []tideui.SoftHint{{Key: "enter", Label: "mirror"}}
		if len(plan.prunePaths) > 0 {
			hints = append(hints, tideui.SoftHint{Key: "p", Label: "toggle prune"})
		}
		hints = append(hints, tideui.SoftHint{Key: "esc", Label: "cancel"})
		rows = append(rows, "", renderer.RenderSoftHints(w, hints...))
		overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "tideftp", Title: "mirror directory", Width: w + 6, Content: renderer.RenderSoftBody(w+6, strings.Join(rows, "\n"))})
		return &overlay
	case overlayQuitConfirm:
		active := countStatus(m.transfers, domain.Active)
		queued := countStatus(m.transfers, domain.Queued)
		rows := []string{
			renderer.Styles.DetailBody.Width(64).Render("Quit with transfers still running?"),
			renderer.Styles.DetailMeta.Width(64).Render(fmt.Sprintf("%d running, %d queued — whatever is mid-file is left partial", active, queued)),
			"",
			renderer.RenderSoftHints(64,
				tideui.SoftHint{Key: "y/enter", Label: "quit"},
				tideui.SoftHint{Key: "esc/n", Label: "stay"}),
		}
		overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "tideftp", Title: "quit", Width: 70, Content: renderer.RenderSoftBody(70, strings.Join(rows, "\n"))})
		return &overlay
	case overlayAbout:
		return m.renderAboutOverlay(renderer)
	case overlayChangelog:
		return m.renderChangelogOverlay(renderer)
	case overlayUpdate:
		rows := []string{}
		switch m.update.state {
		case updateDownloading, updateInstalling:
			verb := "Downloading"
			if m.update.state == updateInstalling {
				verb = "Installing"
			}
			// Percentage in the label, bar underneath — the bar stays a clean
			// run of blocks rather than carrying its own readout.
			rows = append(rows,
				renderer.Styles.DetailBody.Width(64).Render(fmt.Sprintf("%s TideFTP %s… %d%%", verb, m.update.latest.Version, m.update.percent)),
				"",
				updateProgressBar(renderer, m.update.percent, 64),
			)
		case updateInstalled:
			rows = append(rows,
				renderer.Styles.DetailBody.Width(64).Render("Updated to TideFTP "+m.update.latest.Version+"."),
				renderer.Styles.DetailMeta.Width(64).Render("Restarting relaunches with the same arguments."),
			)
			if m.update.removeCommand != "" {
				rows = append(rows, "",
					renderer.Styles.DetailMeta.Width(64).Render("An older copy earlier on PATH still shadows it. Remove it with:"),
					renderer.Styles.DetailMeta.Width(64).Render(m.update.removeCommand))
			}
			rows = append(rows, "", renderer.RenderSoftHints(64,
				tideui.SoftHint{Key: "enter", Label: "restart now"},
				tideui.SoftHint{Key: "esc", Label: "later"}))
		case updateNeedsElevation:
			rows = append(rows,
				renderer.Styles.DetailBody.Width(64).Render("Downloaded TideFTP "+m.update.latest.Version+", but it could not be installed."),
				renderer.Styles.DetailMeta.Width(64).Render("The install location is not writable. Run this outside TideFTP:"),
				renderer.Styles.DetailMeta.Width(64).Render(m.update.manualCommand),
				"", renderer.RenderSoftHints(64,
					tideui.SoftHint{Key: "c", Label: "copy command"},
					tideui.SoftHint{Key: "esc", Label: "close"}))
		case updateFailed:
			message := "The update failed."
			if m.update.err != nil {
				message = m.update.err.Error()
			}
			rows = append(rows,
				renderer.Styles.DetailBody.Width(64).Render("Update failed"),
				renderer.Styles.DetailMeta.Width(64).Render(message),
				"", renderer.RenderSoftHints(64, tideui.SoftHint{Key: "esc", Label: "close"}))
		default:
			rows = append(rows, renderer.Styles.DetailBody.Width(64).Render(fmt.Sprintf("Install TideFTP %s?", m.update.latest.Version)))
			if summary := m.update.latest.Summary; summary != "" {
				rows = append(rows, renderer.Styles.DetailMeta.Width(64).Render(summary))
			}
			if m.queueBusy() {
				rows = append(rows, "", renderer.Styles.DetailMeta.Width(64).Render(fmt.Sprintf(
					"%d running, %d queued — installing replaces the binary, and restarting drops them",
					countStatus(m.transfers, domain.Active), countStatus(m.transfers, domain.Queued))))
			}
			install := "install"
			if m.queueBusy() && !m.updateBusyAck {
				install = "install anyway"
			}
			rows = append(rows, "", renderer.RenderSoftHints(64,
				tideui.SoftHint{Key: "enter", Label: install},
				tideui.SoftHint{Key: "i", Label: "ignore this version"},
				tideui.SoftHint{Key: "esc", Label: "later"}))
		}
		overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "tideftp", Title: updateOverlayTitle(m.update.state), Width: 70, Content: renderer.RenderSoftBody(70, strings.Join(rows, "\n"))})
		return &overlay
	case overlayHostKey:
		if m.hostKeyPrompt == nil {
			return nil
		}
		prompt := m.hostKeyPrompt
		rows := []string{
			renderer.Styles.DetailBody.Width(64).Render("Unknown host key for " + prompt.target.Address()),
			renderer.Styles.DetailMeta.Width(64).Render(prompt.err.Algorithm + " " + prompt.err.Fingerprint),
			"",
			renderer.RenderSoftHints(64,
				tideui.SoftHint{Key: "y", Label: "trust once"},
				tideui.SoftHint{Key: "r", Label: "trust & remember"},
				tideui.SoftHint{Key: "n", Label: "cancel"}),
		}
		overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "tideftp", Title: "unknown host key", Width: 70, Content: renderer.RenderSoftBody(70, strings.Join(rows, "\n"))})
		return &overlay
	case overlayCommandPalette:
		width := min(72, max(48, m.width-8))
		contentWidth := width - 4
		query := m.commandQuery
		if query == "" {
			query = "|"
		} else {
			query += "|"
		}
		commands := m.filteredPaletteCommands()
		rows := []string{
			renderer.Styles.DetailMeta.Width(contentWidth).Render("Search  " + query),
			"",
		}
		if len(commands) == 0 {
			rows = append(rows, renderer.Styles.DetailMeta.Width(contentWidth).Render("No matching commands"))
		}
		for i := 0; i < len(commands); i++ {
			command := commands[i]
			rows = append(rows, renderer.RenderSoftRow(tideui.SoftRow{
				Text:     command.title,
				Suffix:   command.hint,
				Selected: i == m.commandCursor,
			}, contentWidth))
		}
		rows = append(rows, "", renderer.RenderSoftHints(contentWidth,
			tideui.SoftHint{Key: "type", Label: "filter"},
			tideui.SoftHint{Key: "up/down", Label: "select"},
			tideui.SoftHint{Key: "enter", Label: "run"},
			tideui.SoftHint{Key: "esc", Label: "close"},
		))
		overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "tideftp", Title: "command palette", Width: width, Content: renderer.RenderSoftBody(width, strings.Join(rows, "\n"))})
		return &overlay
	case overlayConnections:
		return m.renderConnectionsOverlay(renderer)
	case overlayBookmarks:
		width := min(72, max(48, m.width-8))
		contentWidth := width - 4
		paths, writable := m.bookmarksFor(m.bookmarkPane)
		side := "Local"
		if m.bookmarkPane == paneRemote {
			side = "Remote"
		}
		// No scroll offset: bookmark lists are hand-curated and a screenful is
		// far more than anyone keeps. If that stops being true, overlayHelp
		// above has the offset/visibleRows pattern to copy.
		rows := make([]string, 0, len(paths)+4)
		rows = append(rows, renderer.Styles.DetailMeta.Width(contentWidth).Render(side+" bookmarks"), "")
		if len(paths) == 0 {
			// An empty list still opens, so this line is the only place the
			// user is told what fills it.
			rows = append(rows, renderer.Styles.DetailMeta.Width(contentWidth).Render("No bookmarks yet — B adds the current directory."))
		}
		for i, path := range paths {
			rows = append(rows, renderer.RenderSoftRow(tideui.SoftRow{
				Text:     path,
				Selected: i == m.bookmarkCursor,
			}, contentWidth))
		}
		switch {
		case m.bookmarkArmedFor(m.bookmarkCursor) && m.bookmarkCursor < len(paths):
			rows = append(rows, "", renderer.Styles.StatusError.Width(contentWidth).Render(
				"press d again to remove "+paths[m.bookmarkCursor]))
		case !writable:
			reason := "save this server to bookmark its directories"
			if m.bookmarkPane == paneRemote && !m.connected() {
				reason = "not connected"
			}
			rows = append(rows, "", renderer.Styles.DetailMeta.Width(contentWidth).Render(reason))
		default:
			hints := []tideui.SoftHint{{Key: "enter", Label: "go"}}
			if len(paths) > 0 {
				hints = append(hints, tideui.SoftHint{Key: "dd", Label: "remove"})
			}
			// "shift+b", not "B": RenderSoftHints lowercases every key, so a
			// bare capital would render as `b` — which closes the picker.
			hints = append(hints, tideui.SoftHint{Key: "shift+b", Label: "add current"}, tideui.SoftHint{Key: "esc", Label: "close"})
			rows = append(rows, "", renderer.RenderSoftHints(contentWidth, hints...))
		}
		overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "tideftp", Title: "bookmarks", Width: width, Content: renderer.RenderSoftBody(width, strings.Join(rows, "\n"))})
		return &overlay
	case overlayFileAction:
		if m.fileAction == nil {
			return nil
		}
		width := min(64, max(42, m.width-8))
		contentWidth := width - 4
		prompt := m.fileAction
		rows := []string{}
		title := fileActionLabel(prompt.kind)
		if prompt.kind == fileActionRenameForce {
			rows = append(rows,
				renderer.Styles.DetailBody.Width(contentWidth).Render(fmt.Sprintf("Replace %q?", prompt.text)),
				renderer.Styles.DetailMeta.Width(contentWidth).Render("the existing item is deleted, then "+prompt.oldName+" is renamed"),
				"",
				renderer.RenderSoftHints(contentWidth,
					tideui.SoftHint{Key: "y/enter", Label: "replace"},
					tideui.SoftHint{Key: "esc/n", Label: "cancel"}),
			)
		} else if prompt.kind == fileActionChmod {
			runes := []rune(prompt.text)
			cur := min(max(prompt.cursor, 0), len(runes))
			shown := string(append(runes[:cur], append([]rune{'|'}, runes[cur:]...)...))
			decoded := "?"
			if mode, err := parseChmodMode(prompt.text); err == nil {
				decoded = symbolicPerm(mode)
			}
			rows = append(rows,
				renderer.Styles.DetailBody.Width(contentWidth).Render("chmod "+prompt.oldName),
				renderer.Styles.DetailMeta.Width(contentWidth).Render("Mode  "+shown+"   "+decoded),
				"",
				renderer.RenderSoftHints(contentWidth,
					tideui.SoftHint{Key: "enter", Label: "apply"},
					tideui.SoftHint{Key: "esc", Label: "cancel"}),
			)
		} else if prompt.kind == fileActionDelete {
			names := make([]string, 0, min(5, len(prompt.entries)))
			hasDir := false
			for i, entry := range prompt.entries {
				if entry.IsDir() {
					hasDir = true
				}
				if i < 5 {
					names = append(names, entry.Name)
				}
			}
			headline := fmt.Sprintf("Delete %d item(s)?", len(prompt.entries))
			if prompt.scan != nil {
				// The count is in, so say what is actually going rather than
				// leaving "and their contents" to stand for any number.
				headline = "Delete " + deleteScanCounts(*prompt.scan) + "?"
			}
			rows = append(rows,
				renderer.Styles.DetailBody.Width(contentWidth).Render(headline),
				renderer.Styles.DetailMeta.Width(contentWidth).Render(strings.Join(names, ", ")),
			)
			if hasDir {
				rows = append(rows, renderer.Styles.DetailMeta.Width(contentWidth).Render("a folder is removed with everything inside it"))
			}
			rows = append(rows,
				"",
				renderer.RenderSoftHints(contentWidth,
					tideui.SoftHint{Key: "y/enter", Label: "delete"},
					tideui.SoftHint{Key: "esc/n", Label: "cancel"}),
			)
		} else {
			value := prompt.text
			runes := []rune(value)
			cur := min(max(prompt.cursor, 0), len(runes))
			value = string(append(runes[:cur], append([]rune{'|'}, runes[cur:]...)...))
			rows = append(rows,
				renderer.Styles.DetailMeta.Width(contentWidth).Render("Name  "+value),
				"",
				renderer.RenderSoftHints(contentWidth,
					tideui.SoftHint{Key: "enter", Label: "save"},
					tideui.SoftHint{Key: "esc", Label: "cancel"}),
			)
		}
		overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "tideftp", Title: title, Width: width, Content: renderer.RenderSoftBody(width, strings.Join(rows, "\n"))})
		return &overlay
	case overlayPreview:
		if m.preview == nil {
			return nil
		}
		width := m.previewWidth()
		contentWidth := width - 4
		preview := m.preview
		lines := preview.lines(contentWidth)
		visible := m.previewVisibleRows()
		offset := min(max(0, preview.offset), max(0, len(lines)-visible))
		rows := []string{
			renderer.Styles.DetailMeta.Width(contentWidth).Render(short(preview.summary(), contentWidth)),
			"",
		}
		if len(lines) == 0 {
			rows = append(rows, renderer.Styles.DetailMeta.Width(contentWidth).Render("(empty file)"))
		}
		rows = append(rows, m.renderPreviewRows(renderer, offset, visible, contentWidth)...)
		scroll := fmt.Sprintf("%d-%d/%d", min(len(lines), offset+1), min(len(lines), offset+visible), len(lines))
		if preview.truncated {
			scroll += " (head only)"
		}
		rows = append(rows, "",
			renderer.Styles.DetailMeta.Width(contentWidth).Render("Lines  "+scroll),
			renderer.RenderSoftHints(contentWidth,
				tideui.SoftHint{Key: "up/down", Label: "scroll"},
				tideui.SoftHint{Key: "x", Label: "text/hex"},
				tideui.SoftHint{Key: "esc", Label: "close"}))
		overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "tideftp", Title: "preview · " + preview.name, Width: width, Content: renderer.RenderSoftBody(width, strings.Join(rows, "\n"))})
		return &overlay
	case overlaySettings:
		width := min(60, max(36, m.width-8))
		contentWidth := width - 4
		visible := m.settingsVisibleFields()
		lines := make([]string, 0, len(visible)+6)
		category, cursorLine := "", 0
		for row, field := range visible {
			if next := settingsCategory(field); next != category {
				category = next
				lines = append(lines, renderer.Styles.DetailMeta.Width(contentWidth).Render(category))
			}
			if row == m.settingsCursor {
				cursorLine = len(lines)
			}
			lines = append(lines, renderer.RenderSoftRow(tideui.SoftRow{
				Text:     settingsFieldLabel(field),
				Suffix:   m.settingsFieldValue(field),
				Selected: row == m.settingsCursor,
			}, contentWidth))
		}
		// The list scrolls with the cursor once it outgrows the terminal,
		// instead of running off the bottom of the screen. The margin is the
		// panel's border, padding, hints and the app's own title and status
		// rows.
		if maxLines := max(6, m.height-8); len(lines) > maxLines {
			start := min(max(0, cursorLine-maxLines/2), len(lines)-maxLines)
			lines = lines[start : start+maxLines]
		}
		rows := append(lines, "", renderer.RenderSoftHints(contentWidth,
			tideui.SoftHint{Key: "up/down", Label: "select"},
			tideui.SoftHint{Key: "h/l", Label: "change"},
			tideui.SoftHint{Key: "esc", Label: "close"},
		))
		overlay := renderer.SoftPanelOverlay(tideui.SoftPanel{Prefix: "tideftp", Title: "settings", Width: width, Content: renderer.RenderSoftBody(width, strings.Join(rows, "\n"))})
		return &overlay
	case overlayTransferLab:
		return m.renderTransferLab(renderer)
	case overlayRecovery:
		return m.renderRecoveryOverlay(renderer)
	default:
		return nil
	}
}

// topPaneHeight and bottomPaneHeight return the on-screen height (including
// border and title header) allocated to the local/remote panes and the
// transfers pane, respectively.
func (m Model) topPaneHeight() int {
	bodyHeight := max(1, m.height-2)
	bottom := max(3, int(float64(bodyHeight)*m.bottomSplit.Value()))
	return min(max(5, bodyHeight-bottom), bodyHeight-3)
}

func (m Model) bottomPaneHeight() int {
	bodyHeight := max(1, m.height-2)
	return max(3, bodyHeight-m.topPaneHeight())
}

// filePaneVisibleRows returns how many entry rows (excluding the column
// header) a local/remote pane can draw at the current terminal size. It is
// the window filePane.clamp scrolls the cursor within.
func (m Model) filePaneVisibleRows() int {
	return max(1, m.topPaneHeight()-4)
}

// bottomVisibleRows returns how many content rows (excluding the tab bar)
// are visible inside the transfers pane, i.e. how many rows renderBottomPane
// can actually show for the current terminal size.
func (m Model) bottomVisibleRows() int {
	bodyHeight := max(1, m.bottomPaneHeight()-3)
	return max(0, bodyHeight-1-m.deleteRows()-m.queueProgressRows()-m.activeProgressRows()-m.connectivityBannerRows())
}

// bottomRowCount returns how many rows exist for the currently selected
// bottom-pane tab, regardless of how many are actually visible.
func (m Model) bottomRowCount() int {
	switch m.bottomTab {
	case tabLog:
		return len(m.logs)
	case tabStats:
		return 0 // a fixed live view, nothing to scroll
	default:
		return len(m.bottomTabTransfers())
	}
}

func (m Model) bottomTabLabel() string {
	labels := []string{"queue", "active", "failed", "history", "log", "stats"}
	return labels[int(m.bottomTab)]
}

func formatSize(size int64) string {
	const unit = 1024
	if size < unit {
		return fmt.Sprintf("%d B", size)
	}
	div, exp := int64(unit), 0
	for n := size / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(size)/float64(div), "KMGTPE"[exp])
}

func transferStatus(status domain.TransferStatus) string {
	switch status {
	case domain.Queued:
		return "queued"
	case domain.Active:
		return "active"
	case domain.Failed:
		return "failed"
	case domain.Canceled:
		return "canceled"
	case domain.Done:
		return "done"
	default:
		return "unknown"
	}
}

func countStatus(transfers []domain.Transfer, status domain.TransferStatus) int {
	count := 0
	for _, transfer := range transfers {
		if transfer.Status == status {
			count++
		}
	}
	return count
}

func clampView(value string, width, height int, bg lipgloss.Color) string {
	width, height = max(1, width), max(1, height)
	style := lipgloss.NewStyle().Background(bg)
	lines := strings.Split(value, "\n")
	out := make([]string, height)
	for i := 0; i < height; i++ {
		if i < len(lines) {
			line := ansi.Truncate(lines[i], width, "")
			out[i] = line + style.Render(strings.Repeat(" ", max(0, width-lipgloss.Width(line))))
		} else {
			out[i] = style.Render(strings.Repeat(" ", width))
		}
	}
	return strings.Join(out, "\n")
}

// statusBarPadding is the horizontal padding tideui's StatusBar style adds,
// one column per side.
const statusBarPadding = 2

// align lays left and right out on a single line of exactly width columns.
//
// It must never return more than width: every caller renders the result into
// a fixed-width style, and an over-long line wraps onto a second row. For the
// pane headers and the status bars that silently shifts everything below them
// down, which is how mouse clicks end up on the wrong row. The left side wins
// when there is not enough space, since it holds the title.
func align(left, right string, width int) string {
	width = max(1, width)
	left = ansi.Truncate(left, width, "")
	room := width - lipgloss.Width(left) - 1
	if room <= 0 {
		return left
	}
	if lipgloss.Width(right) > room {
		right = short(right, room)
	}
	gap := max(1, width-lipgloss.Width(left)-lipgloss.Width(right))
	return ansi.Truncate(left+strings.Repeat(" ", gap)+right, width, "")
}
