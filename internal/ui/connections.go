package ui

// The connection manager. One overlay lists the saved servers. Search starts
// with "/", like the file panes' filter, and until then no printable key does
// anything: the other commands are ctrl chords and enter. Once searching, every
// printable key is search text, so typing a host name can never trigger a
// command (the class of bug that closed the old connect form whenever a name
// contained a q).
//
//	/               search; type to narrow the list, or a URL to connect
//	enter           connect to the highlighted row
//	ctrl+e          edit it             ctrl+n  new connection
//	ctrl+d          duplicate it        ctrl+x  delete it (asks first)
//	→               move to the right-hand pane: edit the highlighted row
//	alt+i           import hosts from ~/.ssh/config
//	esc             stop searching, then close
//
// A paste starts a search by itself: pasting a URL is the whole gesture.
// The editor behind ctrl+e/ctrl+n lives in connect_form.go.

import (
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"tideftp/internal/config"
	"tideftp/internal/credstore"
	"tideftp/internal/session"
	"tideftp/internal/sshconfig"
)

// connVisibleRows is how many list rows the overlay shows at once.
const connVisibleRows = 9

// connectionsState is the connections list's own state.
type connectionsState struct {
	query string
	// searching is true while the search line takes input.
	searching bool
	cursor    int
	offset    int
	// confirmDeleteID is the profile a ctrl+x is waiting to delete. While it
	// is set the next key answers: enter deletes, anything else cancels.
	confirmDeleteID string
	// imp is the ssh_config import picker; nil while the list is showing.
	imp *sshImport
}

type connRowKind int

const (
	connRowProfile connRowKind = iota
	connRowQuick
	connRowNew
)

// connRow is one selectable row: a saved profile, the quick-connect row the
// search line produced, or one of the two actions that close the list.
type connRow struct {
	kind    connRowKind
	profile int            // index into Model.profiles, for connRowProfile
	quick   session.Target // for connRowQuick
}

// sshImport is the picker for hosts found in ~/.ssh/config.
type sshImport struct {
	path    string
	entries []sshImportEntry
	cursor  int
	offset  int
}

type sshImportEntry struct {
	target   session.Target
	exists   bool // a saved profile already points at this account
	selected bool
}

// currentUserName is the account name a quick connect without a user falls
// back to, as the command line does.
var currentUserName = sync.OnceValue(func() string {
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return ""
})

// parseQuickConnect reads the search line as a connection: scheme://[user@]host
// [:port][/path], or user@host[:port] for SFTP. Plain words are search text,
// not connections, so a bare "web" is never mistaken for a host. A password in
// the URL is ignored: it would sit in the search line in the clear.
func parseQuickConnect(query string) (session.Target, bool) {
	q := strings.TrimSpace(query)
	if q == "" || strings.ContainsAny(q, " \t") {
		return session.Target{}, false
	}
	if !strings.Contains(q, "://") {
		if !strings.Contains(q, "@") {
			return session.Target{}, false
		}
		q = "sftp://" + q
	}
	u, err := url.Parse(q)
	if err != nil || u.Hostname() == "" {
		return session.Target{}, false
	}
	var protocol string
	switch strings.ToLower(u.Scheme) {
	case "sftp", "ssh":
		protocol = session.ProtocolSFTP
	case "ftp":
		protocol = session.ProtocolFTP
	case "ftps", "ftpes":
		protocol = session.ProtocolFTPS
	case "ftps-implicit":
		protocol = session.ProtocolFTPSImplicit
	default:
		return session.Target{}, false
	}
	port := 0
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n <= 0 || n > 65535 {
			return session.Target{}, false
		}
		port = n
	}
	username := u.User.Username()
	if username == "" && protocol == session.ProtocolSFTP {
		username = currentUserName()
	}
	return session.Target{
		Protocol:  protocol,
		Host:      u.Hostname(),
		Port:      port,
		User:      username,
		StartPath: strings.TrimSpace(u.Path),
	}, true
}

// profileOrder lists profile indexes most recently used first; profiles that
// never connected keep their saved order after them.
func (m Model) profileOrder() []int {
	order := make([]int, len(m.profiles))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		return m.profiles[order[a]].LastUsed > m.profiles[order[b]].LastUsed
	})
	return order
}

// profileMatches reports whether every word of query appears somewhere in the
// profile's name, protocol, user or host.
func profileMatches(p session.Target, query string) bool {
	fields := strings.Fields(strings.ToLower(query))
	if len(fields) == 0 {
		return true
	}
	hay := strings.ToLower(p.Label() + " " + p.Protocol + " " + p.User + "@" + p.Host)
	for _, f := range fields {
		if !strings.Contains(hay, f) {
			return false
		}
	}
	return true
}

// connRows is what the list shows for the current search: the quick-connect
// row when the search line is a connection, then matching profiles, then the
// two actions.
func (m Model) connRows() []connRow {
	var rows []connRow
	if t, ok := parseQuickConnect(m.conns.query); ok {
		rows = append(rows, connRow{kind: connRowQuick, quick: t})
	}
	for _, i := range m.profileOrder() {
		if profileMatches(m.profiles[i], m.conns.query) {
			rows = append(rows, connRow{kind: connRowProfile, profile: i})
		}
	}
	return append(rows, connRow{kind: connRowNew})
}

// clampConnCursor keeps the cursor on a real row and the window around it.
func (m *Model) clampConnCursor() {
	rows := m.connRows()
	m.conns.cursor = min(max(m.conns.cursor, 0), len(rows)-1)
	m.conns.offset = scrollWindow(m.conns.cursor, m.conns.offset, connVisibleRows, len(rows))
}

// scrollWindow returns the first visible row for a window of size visible
// that keeps cursor in view with as little movement as possible.
func scrollWindow(cursor, offset, visible, total int) int {
	if cursor < offset {
		offset = cursor
	}
	if cursor >= offset+visible {
		offset = cursor - visible + 1
	}
	return min(max(offset, 0), max(total-visible, 0))
}

// openConnections shows the manager, fresh: empty search, cursor on the top
// row (the connection used last).
func (m *Model) openConnections() tea.Cmd {
	m.conns = connectionsState{}
	m.overlay = overlayConnections
	return nil
}

func (m *Model) handleConnectionsKey(msg tea.KeyMsg) tea.Cmd {
	if m.conns.imp != nil {
		return m.handleSSHImportKey(msg)
	}
	if m.conns.confirmDeleteID != "" {
		id := m.conns.confirmDeleteID
		m.conns.confirmDeleteID = ""
		if msg.String() != "enter" {
			m.setStatus("delete cancelled")
			return nil
		}
		idx := m.profileIndexByID(id)
		if idx < 0 {
			return nil
		}
		label := m.profiles[idx].Label()
		cmd := m.deleteProfileAt(idx)
		m.clampConnCursor()
		m.setStatus("deleted profile " + label)
		return cmd
	}

	rows := m.connRows()
	row := rows[min(max(m.conns.cursor, 0), len(rows)-1)]
	switch msg.String() {
	case "esc":
		if m.conns.searching {
			m.conns.query, m.conns.searching, m.conns.cursor, m.conns.offset = "", false, 0, 0
			return nil
		}
		m.overlay = overlayNone
		m.setStatus("cancelled")
	case "up", "shift+tab":
		m.conns.cursor--
		m.clampConnCursor()
	case "down", "tab":
		m.conns.cursor++
		m.clampConnCursor()
	case "pgup":
		m.conns.cursor -= connVisibleRows
		m.clampConnCursor()
	case "pgdown":
		m.conns.cursor += connVisibleRows
		m.clampConnCursor()
	case "home":
		m.conns.cursor = 0
		m.clampConnCursor()
	case "end":
		m.conns.cursor = len(rows) - 1
		m.clampConnCursor()
	case "enter":
		return m.activateConnRow(row)
	case "ctrl+e":
		return m.editConnRow(row)
	case "right":
		// Moves focus to the right-hand pane: the editor for this row.
		return m.editConnRow(row)
	case "alt+i":
		// Not ctrl+i: a terminal sends that as tab, so the two cannot be told
		// apart.
		m.setStatus("reading ssh config…")
		return loadSSHConfigCmd(m.sshConfigPath)
	case "ctrl+n":
		return m.openConnectFormFromList(session.Target{Protocol: session.ProtocolSFTP}, connectFieldName)
	case "ctrl+d":
		if row.kind != connRowProfile {
			return nil
		}
		dup := m.profiles[row.profile]
		dup.ID = ""
		dup.Name = dup.Label() + " copy"
		dup.Bookmarks = append([]string(nil), dup.Bookmarks...)
		dup.LastUsed = 0
		return m.openConnectFormFromList(dup, connectFieldName)
	case "ctrl+x":
		if row.kind != connRowProfile {
			return nil
		}
		m.conns.confirmDeleteID = m.profiles[row.profile].ID
	case "backspace":
		if !m.conns.searching {
			return nil
		}
		runes := []rune(m.conns.query)
		if len(runes) == 0 {
			m.conns.searching = false
			return nil
		}
		m.conns.query = string(runes[:len(runes)-1])
		m.conns.cursor, m.conns.offset = 0, 0
	case "ctrl+u":
		if m.conns.searching {
			m.conns.query, m.conns.cursor, m.conns.offset = "", 0, 0
		}
	default:
		if msg.Alt {
			return nil // an unbound alt chord is not text
		}
		text := inputText(msg.Runes)
		switch {
		case m.conns.searching && text != "":
			m.conns.query += text
			m.conns.cursor, m.conns.offset = 0, 0
		case !m.conns.searching && msg.String() == "/":
			m.conns.searching = true
		case !m.conns.searching && msg.Paste && text != "":
			m.conns.searching = true
			m.conns.query += text
			m.conns.cursor, m.conns.offset = 0, 0
		}
	}
	return nil
}

// editConnRow opens the editor on a row: a saved profile edits in place, a
// quick connect becomes a new profile to save, and anything else is blank.
func (m *Model) editConnRow(row connRow) tea.Cmd {
	switch row.kind {
	case connRowProfile:
		return m.openConnectFormFromList(m.profiles[row.profile], connectFieldName)
	case connRowQuick:
		return m.openConnectFormFromList(row.quick, connectFieldName)
	default:
		return m.openConnectFormFromList(session.Target{Protocol: session.ProtocolSFTP}, connectFieldName)
	}
}

// activateConnRow is what enter does on a row.
func (m *Model) activateConnRow(row connRow) tea.Cmd {
	switch row.kind {
	case connRowProfile:
		return m.connectToServer(row.profile)
	case connRowQuick:
		return m.connectQuick(row.quick)
	case connRowNew:
		return m.openConnectFormFromList(session.Target{Protocol: session.ProtocolSFTP}, connectFieldName)
	}
	return nil
}

// connectToServer dials profile i. An SFTP profile using agent/key auth can
// connect with no interaction. FTP/FTPS, and SFTP profiles set to password
// auth, need a password: it is looked up in the keyring, and if it isn't there
// the editor opens on the Password field instead.
func (m *Model) connectToServer(i int) tea.Cmd {
	target := m.profiles[i]
	if !target.PasswordAuth() {
		m.overlay = overlayNone
		return m.connect(target, session.Credentials{})
	}
	if m.creds == nil {
		return m.openConnectFormFromList(target, connectFieldPassword)
	}
	return serverConnectLookupCmd(m.creds, target)
}

// connectQuick dials a connection typed into the search line, without saving
// it. One that needs a password opens the editor on it, still unsaved.
func (m *Model) connectQuick(target session.Target) tea.Cmd {
	if !target.PasswordAuth() {
		m.overlay = overlayNone
		return m.connect(target, session.Credentials{})
	}
	cmd := m.openConnectFormFromList(target, connectFieldPassword)
	m.connectForm.quick = true
	m.setStatus("enter password for " + target.Label())
	return cmd
}

// serverConnectMsg carries the result of the keyring lookup a direct connect
// to a password profile kicks off.
type serverConnectMsg struct {
	target   session.Target
	password string
	found    bool
}

func serverConnectLookupCmd(store credstore.Store, target session.Target) tea.Cmd {
	key := credentialKey(target)
	return func() tea.Msg {
		password, ok, err := store.Get(key)
		return serverConnectMsg{target: target, password: password, found: ok && err == nil}
	}
}

// markProfileUsed stamps a profile's last-connected time.
func (m *Model) markProfileUsed(id string) tea.Cmd {
	idx := m.profileIndexByID(id)
	if idx < 0 {
		return nil
	}
	m.profiles[idx].LastUsed = time.Now().Unix()
	return m.persist()
}

// sshImportMsg carries the hosts read from the user's ssh config.
type sshImportMsg struct {
	path    string
	entries []sshconfig.Entry
	err     error
}

// loadSSHConfigCmd reads the ssh config off the Update goroutine. An empty
// path means ~/.ssh/config.
func loadSSHConfigCmd(path string) tea.Cmd {
	return func() tea.Msg {
		home, _ := os.UserHomeDir()
		if path == "" {
			path = filepath.Join(home, ".ssh", "config")
		}
		entries, err := sshconfig.Load(path, home)
		return sshImportMsg{path: path, entries: entries, err: err}
	}
}

// sameAccount compares two targets as accounts, treating an unset port as the
// protocol's default so "host" and "host:22" are the same server.
func sameAccount(a, b session.Target) bool {
	port := func(t session.Target) int {
		if t.Port == 0 {
			return session.DefaultPort(t.Protocol)
		}
		return t.Port
	}
	return a.Protocol == b.Protocol && a.Host == b.Host && a.User == b.User && port(a) == port(b)
}

// applySSHImport opens the import picker on what the config held.
func (m *Model) applySSHImport(msg sshImportMsg) {
	if m.overlay != overlayConnections {
		return
	}
	if msg.err != nil {
		m.setError("read ssh config: " + msg.err.Error())
		return
	}
	imp := &sshImport{path: msg.path}
	for _, e := range msg.entries {
		t := session.Target{
			Name:         e.Alias,
			Protocol:     session.ProtocolSFTP,
			Host:         e.HostName,
			Port:         e.Port,
			User:         e.User,
			IdentityFile: e.IdentityFile,
		}
		if t.User == "" {
			t.User = currentUserName()
		}
		entry := sshImportEntry{target: t}
		for _, p := range m.profiles {
			if sameAccount(p, t) {
				entry.exists = true
				break
			}
		}
		entry.selected = !entry.exists
		imp.entries = append(imp.entries, entry)
	}
	if len(imp.entries) == 0 {
		m.setStatus("no hosts found in " + msg.path)
		return
	}
	m.conns.imp = imp
	m.setStatus("choose the hosts to import")
}

func (m *Model) handleSSHImportKey(msg tea.KeyMsg) tea.Cmd {
	imp := m.conns.imp
	move := func(delta int) {
		imp.cursor = min(max(imp.cursor+delta, 0), len(imp.entries)-1)
		imp.offset = scrollWindow(imp.cursor, imp.offset, connVisibleRows, len(imp.entries))
	}
	switch msg.String() {
	case "esc":
		m.conns.imp = nil
	case "up", "shift+tab":
		move(-1)
	case "down", "tab":
		move(1)
	case "pgup":
		move(-connVisibleRows)
	case "pgdown":
		move(connVisibleRows)
	case "home":
		move(-len(imp.entries))
	case "end":
		move(len(imp.entries))
	case " ":
		if e := &imp.entries[imp.cursor]; !e.exists {
			e.selected = !e.selected
		}
	case "a":
		all := true
		for _, e := range imp.entries {
			if !e.exists && !e.selected {
				all = false
			}
		}
		for i := range imp.entries {
			if !imp.entries[i].exists {
				imp.entries[i].selected = !all
			}
		}
	case "enter":
		return m.importSelectedHosts()
	}
	return nil
}

// importSelectedHosts saves the ticked hosts as profiles. With nothing ticked
// it imports the highlighted one, so a single host is just enter.
func (m *Model) importSelectedHosts() tea.Cmd {
	imp := m.conns.imp
	var picked []session.Target
	for _, e := range imp.entries {
		if e.selected && !e.exists {
			picked = append(picked, e.target)
		}
	}
	if len(picked) == 0 {
		if e := imp.entries[imp.cursor]; !e.exists {
			picked = append(picked, e.target)
		}
	}
	if len(picked) == 0 {
		m.setError("nothing to import — every host is already saved")
		return nil
	}
	for _, t := range picked {
		t.ID = config.NewProfileID()
		m.profiles = append(m.profiles, t)
	}
	m.conns.imp = nil
	m.conns.query, m.conns.searching, m.conns.cursor, m.conns.offset = "", false, 0, 0
	m.setStatus("imported " + strconv.Itoa(len(picked)) + " host(s) from ssh config")
	return m.persist()
}

// formatAgo renders how long ago unix was, coarsely: connection lists want
// "2d ago", not a timestamp.
func formatAgo(unix int64, now time.Time) string {
	if unix <= 0 {
		return ""
	}
	d := now.Sub(time.Unix(unix, 0))
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return strconv.Itoa(int(d/time.Minute)) + "m ago"
	case d < 24*time.Hour:
		return strconv.Itoa(int(d/time.Hour)) + "h ago"
	case d < 14*24*time.Hour:
		return strconv.Itoa(int(d/(24*time.Hour))) + "d ago"
	case d < 365*24*time.Hour:
		return strconv.Itoa(int(d/(7*24*time.Hour))) + "w ago"
	default:
		return strconv.Itoa(int(d/(365*24*time.Hour))) + "y ago"
	}
}
