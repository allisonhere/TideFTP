package ui

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"tideftp/internal/config"
	"tideftp/internal/credstore"
	"tideftp/internal/domain"
	"tideftp/internal/session"
)

// connectField names one row of the connection editor, in display order. Most
// are editable fields; connectFieldAdvanced is the toggle that reveals the
// rarely-used ones, connectFieldTest tries the connection without saving it, and
// connectFieldAction is the "save & connect" row that ends the form.
type connectField int

const (
	connectFieldName connectField = iota
	connectFieldProtocol
	connectFieldHost
	connectFieldPort
	connectFieldUsername
	connectFieldAuth
	connectFieldPassword
	connectFieldRemember
	connectFieldIdentity
	connectFieldKeyPassphrase
	connectFieldPath
	connectFieldAdvanced
	connectFieldKnownHosts
	connectFieldHostKeyPolicy
	connectFieldFTPSVerify
	connectFieldFTPSCA
	connectFieldTest
	connectFieldAction
	connectFieldCount
)

// connectProtocols is the protocol picker's cycle order. The two FTPS
// flavours are separate entries because a server speaks one or the other and
// they default to different ports; see session.IsFTPS.
var connectProtocols = []string{
	session.ProtocolSFTP,
	session.ProtocolFTP,
	session.ProtocolFTPS,
	session.ProtocolFTPSImplicit,
}

// connectAuthChoices is the Auth picker's cycle order. It only applies to
// SFTP — FTP and FTPS have no other way to authenticate, so they force
// "password" without showing the field at all; see connectAuthMode.
var connectAuthChoices = []string{"agent/key", "password"}

// connectFTPSVerifyChoices is the FTPS Verify picker's cycle order.
var connectFTPSVerifyChoices = []string{"verify", "insecure"}

// connectRememberChoices is the Remember picker's cycle order.
var connectRememberChoices = []string{"no", "yes"}

// connectHostKeyPolicyChoices is the SFTP Host Keys picker's cycle order.
// "ask" is index 0 and maps to the empty (default) policy.
var connectHostKeyPolicyChoices = []string{"ask", "strict", "off"}

func hostKeyPolicyIndex(policy string) int {
	switch session.NormalizeHostKeyPolicy(policy) {
	case session.HostKeyStrict:
		return 1
	case session.HostKeyOff:
		return 2
	default:
		return 0
	}
}

func hostKeyPolicyValue(index int) string {
	switch index {
	case 1:
		return session.HostKeyStrict
	case 2:
		return session.HostKeyOff
	default:
		return session.HostKeyAsk
	}
}

const connectIdentityBrowserHeight = 10

// connectDeleteWindow is how long a first ctrl+x stays armed.
const connectDeleteWindow = 5 * time.Second

// connectFormValue holds the editor's field values. Protocol is an index into
// connectProtocols; the remaining fields, including name, are free text.
//
// fresh marks a free-text field as still showing what it was prefilled with —
// from a saved profile — rather than something the user typed. The first
// character typed into a fresh field replaces its value instead of being
// inserted into it, the way selecting a form field's whole text before typing
// over it would; any other edit (backspace, delete, ctrl+u) marks it not
// fresh, so typing again only ever inserts.
type connectFormValue struct {
	// id is the saved profile being edited; empty for a connection that has
	// not been saved yet. It is what makes "edit" mean edit: host, port and
	// user can change without the profile becoming a different one.
	id string
	// quick marks a one-off connection typed into the list's search line:
	// connecting from the editor does not save it (ctrl+s does).
	quick bool
	// returnToList sends esc back to the connections list rather than
	// closing everything, when the editor was opened from it.
	returnToList bool
	// advanced reveals the host-key and certificate fields.
	advanced bool

	name          string
	protocol      int
	host          string
	port          string
	username      string
	auth          int
	password      string
	remember      bool
	identity      string
	keyPassphrase string
	knownHosts    string
	hostKeyPolicy int
	ftpsVerify    int
	ftpsCA        string
	path          string
	fresh         [connectFieldCount]bool

	// note is the editor's own message (test results, a delete waiting for
	// its second press), shown instead of the global status as a colored
	// pill, noteLabel, in front of the text. noteLabel is empty for no note.
	note      string
	noteLabel string
	noteTone  pillTone
	// testing is true while a test connection is in flight.
	testing bool
	// deleteExpiry is when a first ctrl+x stops being armed.
	deleteExpiry time.Time
}

// authIndex maps a persisted Target.Auth onto the Auth picker.
func authIndex(auth string) int {
	if session.NormalizeAuth(auth) == session.AuthPassword {
		return 1
	}
	return 0
}

// authValue is the Target.Auth the form persists. Only SFTP has a choice, so
// FTP/FTPS always store the default rather than a redundant "password".
func (m Model) authValue() string {
	if connectProtocols[m.connectForm.protocol] == "sftp" && m.connectAuthMode() == "password" {
		return session.AuthPassword
	}
	return session.AuthAgentKey
}

// connectAuthMode reports how the form will authenticate: always "password"
// for FTP/FTPS, since they have no other method, or whichever the Auth field
// is set to for SFTP.
func (m Model) connectAuthMode() string {
	if connectProtocols[m.connectForm.protocol] != "sftp" {
		return "password"
	}
	return connectAuthChoices[m.connectForm.auth]
}

// connectHasAdvanced reports whether the current protocol has any advanced
// fields to reveal. Plain FTP has none.
func (m Model) connectHasAdvanced() bool {
	protocol := connectProtocols[m.connectForm.protocol]
	return protocol == session.ProtocolSFTP || session.IsFTPS(protocol)
}

// connectFieldVisible reports whether field is shown and reachable in the
// form's current state. Auth, Identity, and the host-key fields only matter
// for SFTP; Identity only when the resolved auth mode actually offers a key
// (there is nothing to name a key file for if the connection will
// authenticate with a password); Password only when the resolved auth mode
// uses one; Remember only alongside Password, and only when a credstore was
// actually wired in — offering to remember a password nothing can store it
// would just be confusing; the certificate fields only matter for FTPS, and
// the CA file only when Verify is not already "insecure". The fields behind
// the Advanced toggle are reachable only while it is open.
func (m Model) connectFieldVisible(field connectField) bool {
	protocol := connectProtocols[m.connectForm.protocol]
	switch field {
	case connectFieldAuth:
		return protocol == "sftp"
	case connectFieldPassword:
		return m.connectAuthMode() == "password"
	case connectFieldRemember:
		return m.connectAuthMode() == "password" && m.creds != nil
	case connectFieldIdentity:
		return protocol == "sftp" && m.connectAuthMode() != "password"
	case connectFieldKeyPassphrase:
		return protocol == "sftp" && m.connectAuthMode() != "password"
	case connectFieldAdvanced:
		return m.connectHasAdvanced()
	case connectFieldKnownHosts, connectFieldHostKeyPolicy:
		return protocol == "sftp" && m.connectForm.advanced
	case connectFieldFTPSVerify:
		return session.IsFTPS(protocol) && m.connectForm.advanced
	case connectFieldFTPSCA:
		return session.IsFTPS(protocol) && m.connectForm.advanced && connectFTPSVerifyChoices[m.connectForm.ftpsVerify] != "insecure"
	default:
		return true
	}
}

// credentialsFromForm builds what Dial needs to authenticate and verify the
// host. The identity path is also saved on the target; secrets stay here.
// PasswordOnly is set only for SFTP, where choosing
// "password" explicitly means skipping the agent and key files rather than
// merely offering Password as a fallback after them.
func (m Model) credentialsFromForm() session.Credentials {
	protocol := connectProtocols[m.connectForm.protocol]
	var creds session.Credentials
	if m.connectAuthMode() == "password" {
		creds.Password = m.connectForm.password
		creds.PasswordOnly = protocol == "sftp"
	}
	if protocol == "sftp" {
		creds.IdentityFile = strings.TrimSpace(m.connectForm.identity)
		creds.KeyPassphrase = m.connectForm.keyPassphrase
		creds.KnownHostsPath = strings.TrimSpace(m.connectForm.knownHosts)
	}
	if session.IsFTPS(protocol) {
		creds.FTPSCAFile = strings.TrimSpace(m.connectForm.ftpsCA)
		creds.FTPSInsecure = connectFTPSVerifyChoices[m.connectForm.ftpsVerify] == "insecure"
	}
	return creds
}

// profileKey identifies an account on a server: protocol, host, port, and
// user together. A profile's own identity is its ID; this is what a stored
// password and a command-line target are matched by.
type profileKey struct {
	protocol, host string
	port           int
	user           string
}

func targetKey(t session.Target) profileKey {
	return profileKey{protocol: t.Protocol, host: t.Host, port: t.Port, user: t.User}
}

// credentialKey is the opaque key a stored password lives under: the same
// identity targetKey uses, not target.Name, so renaming a saved profile
// never orphans its stored password. The format lives in credstore.Key so the
// non-interactive CLI resolves the same key.
func credentialKey(t session.Target) string {
	k := targetKey(t)
	return credstore.Key(k.protocol, k.host, k.port, k.user)
}

// profileIndexByID returns the index of the saved profile with this ID, or -1.
func (m Model) profileIndexByID(id string) int {
	if id == "" {
		return -1
	}
	for i, p := range m.profiles {
		if p.ID == id {
			return i
		}
	}
	return -1
}

// profileIndexOf returns the index of the saved profile target belongs to, or
// -1. A target that carries an ID is matched by it alone. One that does not —
// dialled from the command line — is matched by account, so bookmarks made
// during such a session land on the profile for the same server.
func (m Model) profileIndexOf(target session.Target) int {
	if target.ID != "" {
		return m.profileIndexByID(target.ID)
	}
	key := targetKey(target)
	for i, p := range m.profiles {
		if targetKey(p) == key {
			return i
		}
	}
	return -1
}

// otherProfileUsesKey reports whether a profile other than exceptID is for the
// same account as key, and so shares its stored password.
func (m Model) otherProfileUsesKey(key profileKey, exceptID string) bool {
	for _, p := range m.profiles {
		if p.ID != exceptID && targetKey(p) == key {
			return true
		}
	}
	return false
}

// markConnectFieldsFresh flags the given fields as showing a prefilled value
// rather than something the user typed — see connectFormValue.fresh.
func (m *Model) markConnectFieldsFresh(fields ...connectField) {
	for _, f := range fields {
		m.connectForm.fresh[f] = true
	}
}

func protocolIndex(protocol string) int {
	for i, p := range connectProtocols {
		if p == protocol {
			return i
		}
	}
	return 0
}

// openConnectForm opens the editor on a blank new connection.
func (m *Model) openConnectForm() tea.Cmd {
	return m.openConnectFormFor(session.Target{Protocol: session.ProtocolSFTP}, connectFieldName)
}

// advancedIsCustom reports whether src sets anything behind the Advanced
// toggle, so a profile that depends on a custom CA or known_hosts file does
// not hide that from the person editing it.
func advancedIsCustom(src session.Target) bool {
	if session.IsFTPS(src.Protocol) {
		return src.FTPSCAFile != "" || src.FTPSInsecure
	}
	if src.Protocol == session.ProtocolSFTP || src.Protocol == "" {
		return src.KnownHosts != "" || session.NormalizeHostKeyPolicy(src.HostKeyPolicy) != session.HostKeyAsk
	}
	return false
}

// openConnectFormFor shows the editor prefilled from src, with focus on the
// given field. A src carrying an ID edits that saved profile; one without is
// a new connection. A brand-new src has no stored password to look up.
func (m *Model) openConnectFormFor(src session.Target, focus connectField) tea.Cmd {
	m.connectForm = connectFormValue{
		id:            src.ID,
		advanced:      advancedIsCustom(src),
		name:          src.Name,
		protocol:      protocolIndex(src.Protocol),
		host:          src.Host,
		username:      src.User,
		path:          src.StartPath,
		hostKeyPolicy: hostKeyPolicyIndex(src.HostKeyPolicy),
		auth:          authIndex(src.Auth),
		identity:      src.IdentityFile,
		knownHosts:    src.KnownHosts,
		ftpsCA:        src.FTPSCAFile,
		ftpsVerify:    boolToIndex(src.FTPSInsecure),
	}
	if src.Port != 0 {
		m.connectForm.port = strconv.Itoa(src.Port)
	}
	m.markConnectFieldsFresh(connectFieldName, connectFieldHost, connectFieldPort, connectFieldUsername, connectFieldPath, connectFieldIdentity, connectFieldKnownHosts, connectFieldFTPSCA)
	m.connectField = focus
	m.connectCursor = 0
	m.connectIdentityBrowse = false
	m.overlay = overlayConnect
	if src.Host == "" {
		// Nothing to look up for a blank form; invalidate any lookup still in
		// flight for the form it replaced.
		m.connectCredToken++
		return nil
	}
	return m.beginCredentialLookup(src)
}

// openConnectFormFromList is openConnectFormFor for the connections list: esc
// goes back to it.
func (m *Model) openConnectFormFromList(src session.Target, focus connectField) tea.Cmd {
	cmd := m.openConnectFormFor(src, focus)
	m.connectForm.returnToList = true
	return cmd
}

func connectFieldLabel(field connectField) string {
	switch field {
	case connectFieldName:
		return "Name"
	case connectFieldProtocol:
		return "Protocol"
	case connectFieldHost:
		return "Host"
	case connectFieldPort:
		return "Port"
	case connectFieldUsername:
		return "Username"
	case connectFieldAuth:
		return "Auth"
	case connectFieldPassword:
		return "Password"
	case connectFieldRemember:
		return "Remember"
	case connectFieldIdentity:
		return "Identity"
	case connectFieldKeyPassphrase:
		return "Key Passphrase"
	case connectFieldKnownHosts:
		return "Known Hosts"
	case connectFieldHostKeyPolicy:
		return "Host Keys"
	case connectFieldFTPSVerify:
		return "Verify"
	case connectFieldFTPSCA:
		return "CA File"
	case connectFieldPath:
		return "Start Path"
	case connectFieldAdvanced:
		return "Advanced"
	case connectFieldTest:
		return "Test connection"
	case connectFieldAction:
		return ""
	}
	return ""
}

// connectFieldPlaceholder is what an empty, unfocused field shows so that
// "blank" reads as a default rather than a mistake.
func (m Model) connectFieldPlaceholder(field connectField) string {
	switch field {
	case connectFieldName:
		return "auto"
	case connectFieldPort:
		return fmt.Sprintf("default %d", session.DefaultPort(connectProtocols[m.connectForm.protocol]))
	case connectFieldPath:
		return "/"
	case connectFieldIdentity:
		return "agent / default keys"
	case connectFieldKnownHosts:
		return "default"
	case connectFieldFTPSCA:
		return "system roots"
	}
	return ""
}

func (m Model) connectFieldValue(field connectField) string {
	switch field {
	case connectFieldName:
		return m.connectForm.name
	case connectFieldProtocol:
		return connectProtocols[m.connectForm.protocol]
	case connectFieldHost:
		return m.connectForm.host
	case connectFieldPort:
		return m.connectForm.port
	case connectFieldUsername:
		return m.connectForm.username
	case connectFieldAuth:
		return connectAuthChoices[m.connectForm.auth]
	case connectFieldPassword:
		return m.connectForm.password
	case connectFieldRemember:
		return connectRememberChoices[boolToIndex(m.connectForm.remember)]
	case connectFieldIdentity:
		return m.connectForm.identity
	case connectFieldKeyPassphrase:
		return m.connectForm.keyPassphrase
	case connectFieldKnownHosts:
		return m.connectForm.knownHosts
	case connectFieldHostKeyPolicy:
		return connectHostKeyPolicyChoices[m.connectForm.hostKeyPolicy]
	case connectFieldFTPSVerify:
		return connectFTPSVerifyChoices[m.connectForm.ftpsVerify]
	case connectFieldFTPSCA:
		return m.connectForm.ftpsCA
	case connectFieldPath:
		return m.connectForm.path
	case connectFieldAdvanced:
		if m.connectForm.advanced {
			return "hide"
		}
		return "show"
	}
	return ""
}

func (m *Model) setConnectFieldValue(field connectField, value string) {
	switch field {
	case connectFieldName:
		m.connectForm.name = value
	case connectFieldHost:
		m.connectForm.host = value
	case connectFieldPort:
		m.connectForm.port = value
	case connectFieldUsername:
		m.connectForm.username = value
	case connectFieldPassword:
		m.connectForm.password = value
	case connectFieldIdentity:
		m.connectForm.identity = value
	case connectFieldKeyPassphrase:
		m.connectForm.keyPassphrase = value
	case connectFieldKnownHosts:
		m.connectForm.knownHosts = value
	case connectFieldFTPSCA:
		m.connectForm.ftpsCA = value
	case connectFieldPath:
		m.connectForm.path = value
	}
}

// connectChoiceField reports whether the given row is a cycled picker, a
// toggle or the action row rather than free text.
func connectChoiceField(field connectField) bool {
	switch field {
	case connectFieldProtocol, connectFieldAuth, connectFieldRemember, connectFieldHostKeyPolicy, connectFieldFTPSVerify, connectFieldAdvanced, connectFieldTest, connectFieldAction:
		return true
	default:
		return false
	}
}

// boolToIndex is connectRememberChoices' bool-to-cycle-index mapping: false
// is "no" (index 0), true is "yes" (index 1).
func boolToIndex(b bool) int {
	if b {
		return 1
	}
	return 0
}

// connectFieldDisplay returns the value shown for field, with a caret inserted
// when it is the focused free-text field. Password is masked either way, since
// it is shown even while unfocused whenever the auth mode calls for one.
func (m Model) connectFieldDisplay(field connectField) string {
	value := m.connectFieldValue(field)
	if field == connectFieldPassword || field == connectFieldKeyPassphrase {
		value = strings.Repeat("•", len([]rune(value)))
	}
	if field == m.connectField && !connectChoiceField(field) {
		runes := []rune(value)
		cur := min(max(m.connectCursor, 0), len(runes))
		runes = append(runes[:cur], append([]rune{'|'}, runes[cur:]...)...)
		return string(runes)
	}
	if value == "" && !connectChoiceField(field) {
		if hint := m.connectFieldPlaceholder(field); hint != "" {
			return "(" + hint + ")"
		}
	}
	return value
}

// moveConnectField steps to the next (or previous) visible field, skipping
// over rows the current protocol and auth mode hide.
func (m *Model) moveConnectField(delta int) {
	n := int(connectFieldCount)
	next := m.connectField
	for range n {
		next = connectField((int(next) + delta + n) % n)
		if m.connectFieldVisible(next) {
			break
		}
	}
	m.connectField = next
	m.connectCursor = len([]rune(m.connectFieldValue(m.connectField)))
}

// focusConnectField puts focus on field, and the caret at the end of its text.
func (m *Model) focusConnectField(field connectField) {
	m.connectField = field
	m.connectCursor = len([]rune(m.connectFieldValue(field)))
}

func (m *Model) moveConnectCursor(delta int) {
	runes := []rune(m.connectFieldValue(m.connectField))
	m.connectCursor = min(max(m.connectCursor+delta, 0), len(runes))
}

func (m *Model) cycleConnectChoice(delta int) tea.Cmd {
	switch m.connectField {
	case connectFieldProtocol:
		n := len(connectProtocols)
		m.connectForm.protocol = (m.connectForm.protocol + delta + n) % n
	case connectFieldAuth:
		n := len(connectAuthChoices)
		m.connectForm.auth = (m.connectForm.auth + delta + n) % n
	case connectFieldFTPSVerify:
		n := len(connectFTPSVerifyChoices)
		m.connectForm.ftpsVerify = (m.connectForm.ftpsVerify + delta + n) % n
	case connectFieldHostKeyPolicy:
		n := len(connectHostKeyPolicyChoices)
		m.connectForm.hostKeyPolicy = (m.connectForm.hostKeyPolicy + delta + n) % n
	case connectFieldRemember:
		m.connectForm.remember = !m.connectForm.remember
	case connectFieldAdvanced:
		m.connectForm.advanced = !m.connectForm.advanced
	}
	return nil
}

func (m *Model) editConnectField(s string) {
	if m.connectForm.fresh[m.connectField] {
		m.setConnectFieldValue(m.connectField, "")
		m.connectCursor = 0
	}
	m.connectForm.fresh[m.connectField] = false
	runes := []rune(m.connectFieldValue(m.connectField))
	cur := min(max(m.connectCursor, 0), len(runes))
	inserted := []rune(s)
	runes = append(runes[:cur], append(inserted, runes[cur:]...)...)
	m.setConnectFieldValue(m.connectField, string(runes))
	m.connectCursor = cur + len(inserted)
}

func (m *Model) editConnectFieldBackspace() {
	if connectChoiceField(m.connectField) {
		return
	}
	m.connectForm.fresh[m.connectField] = false
	runes := []rune(m.connectFieldValue(m.connectField))
	cur := min(max(m.connectCursor, 0), len(runes))
	if cur == 0 {
		return
	}
	runes = append(runes[:cur-1], runes[cur:]...)
	m.setConnectFieldValue(m.connectField, string(runes))
	m.connectCursor = cur - 1
}

func (m *Model) editConnectFieldDelete() {
	if connectChoiceField(m.connectField) {
		return
	}
	m.connectForm.fresh[m.connectField] = false
	runes := []rune(m.connectFieldValue(m.connectField))
	cur := min(max(m.connectCursor, 0), len(runes))
	if cur >= len(runes) {
		return
	}
	runes = append(runes[:cur], runes[cur+1:]...)
	m.setConnectFieldValue(m.connectField, string(runes))
}

// openConnectIdentityBrowser shows a local file browser inside the connect
// overlay so the SFTP Identity field can be filled without leaving the form.
func (m *Model) openConnectIdentityBrowser() {
	if m.connectField != connectFieldIdentity || !m.connectFieldVisible(connectFieldIdentity) {
		return
	}
	m.connectIdentityPane = filePane{
		title:      "Identity",
		path:       m.local.path,
		entries:    append([]domain.Entry(nil), m.local.entries...),
		cursor:     m.local.cursor,
		offset:     m.local.offset,
		showHidden: true,
		selected:   map[string]bool{},
	}
	m.prependPaneParent(&m.connectIdentityPane, m.localFS, listingNavigate)
	m.connectIdentityPane.clamp(connectIdentityBrowserHeight - 1)
	m.connectIdentityBrowse = true
	m.setStatus("browse to an identity file")
}

func (m *Model) navigateConnectIdentityParent() tea.Cmd {
	parent := m.localFS.Parent(m.connectIdentityPane.path)
	if parent == m.connectIdentityPane.path {
		return nil
	}
	return m.navigateTo(paneIdentity, parent)
}

// chooseConnectIdentityEntry handles the highlighted local entry while the
// Identity browser is open. Directories are opened; files are copied into the
// field and return the user to the form.
func (m *Model) chooseConnectIdentityEntry() tea.Cmd {
	if !m.connectIdentityBrowse {
		return nil
	}
	entry, found := m.connectIdentityPane.current()
	if !found {
		m.setError("highlight a local key file first")
		return nil
	}
	if isParentDirEntry(entry) {
		return m.navigateConnectIdentityParent()
	}
	if entry.IsDir() {
		dirPath := m.localFS.Child(m.connectIdentityPane.path, entry.Name)
		m.setStatus("browsing " + dirPath)
		return m.navigateTo(paneIdentity, dirPath)
	}
	path := m.localFS.Child(m.connectIdentityPane.path, entry.Name)
	m.connectForm.identity = path
	m.connectCursor = len([]rune(path))
	m.connectForm.fresh[connectFieldIdentity] = false
	m.connectIdentityBrowse = false
	m.setStatus("identity file " + path)
	return nil
}

func (m *Model) handleConnectIdentityBrowseKey(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "esc", "q":
		m.connectIdentityBrowse = false
		m.setStatus("identity browse cancelled")
	case "up", "k":
		m.connectIdentityPane.cursor--
		m.connectIdentityPane.clamp(connectIdentityBrowserHeight - 1)
	case "down", "j":
		m.connectIdentityPane.cursor++
		m.connectIdentityPane.clamp(connectIdentityBrowserHeight - 1)
	case "pgup":
		m.connectIdentityPane.cursor -= 10
		m.connectIdentityPane.clamp(connectIdentityBrowserHeight - 1)
	case "pgdown":
		m.connectIdentityPane.cursor += 10
		m.connectIdentityPane.clamp(connectIdentityBrowserHeight - 1)
	case "home":
		m.connectIdentityPane.cursor = 0
		m.connectIdentityPane.clamp(connectIdentityBrowserHeight - 1)
	case "end":
		m.connectIdentityPane.cursor = len(m.connectIdentityPane.entries) - 1
		m.connectIdentityPane.clamp(connectIdentityBrowserHeight - 1)
	case "backspace", "h":
		return m.navigateConnectIdentityParent()
	case "enter", "ctrl+b", "l":
		return m.chooseConnectIdentityEntry()
	}
	return nil
}

// setFormNote sets the editor's message: a colored pill saying what happened,
// and the detail beside it. An empty label clears it.
func (m *Model) setFormNote(tone pillTone, label, text string) {
	m.connectForm.note, m.connectForm.noteLabel, m.connectForm.noteTone = text, label, tone
}

// formError reports a validation failure and moves focus to the field at
// fault, so the message and the thing to fix are in the same place.
func (m *Model) formError(field connectField, message string) {
	m.setError(message)
	m.focusConnectField(field)
}

// targetFromForm validates the form and builds the target it describes. On a
// validation failure it sets the form's error, focuses the offending field,
// and returns ok=false.
func (m *Model) targetFromForm() (session.Target, bool) {
	m.setFormNote(toneNeutral, "", "")
	host := strings.TrimSpace(m.connectForm.host)
	if host == "" {
		m.formError(connectFieldHost, "host is required")
		return session.Target{}, false
	}
	port := 0
	if p := strings.TrimSpace(m.connectForm.port); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n <= 0 || n > 65535 {
			m.formError(connectFieldPort, "port must be a number 1-65535")
			return session.Target{}, false
		}
		port = n
	}
	protocol := connectProtocols[m.connectForm.protocol]
	target := session.Target{
		ID:            m.connectForm.id,
		Name:          strings.TrimSpace(m.connectForm.name),
		Protocol:      protocol,
		Host:          host,
		Port:          port,
		User:          strings.TrimSpace(m.connectForm.username),
		StartPath:     strings.TrimSpace(m.connectForm.path),
		HostKeyPolicy: hostKeyPolicyValue(m.connectForm.hostKeyPolicy),
		Auth:          m.authValue(),
	}
	if protocol == session.ProtocolSFTP {
		target.IdentityFile = strings.TrimSpace(m.connectForm.identity)
		target.KnownHosts = strings.TrimSpace(m.connectForm.knownHosts)
	} else {
		target.HostKeyPolicy = session.HostKeyAsk
	}
	if session.IsFTPS(protocol) {
		target.FTPSInsecure = connectFTPSVerifyChoices[m.connectForm.ftpsVerify] == "insecure"
		if !target.FTPSInsecure {
			target.FTPSCAFile = strings.TrimSpace(m.connectForm.ftpsCA)
		}
	}
	return target, true
}

// saveFormTarget stores target as a profile: a new one gets a fresh ID, an
// existing one is replaced in place (keeping the bookmarks and last-used time
// the form has no field for). A password stored under the old account is
// forgotten when the edit moved the profile to a different one and nothing
// else shares it. It returns the target as saved, carrying its ID.
func (m *Model) saveFormTarget(target session.Target) (session.Target, tea.Cmd) {
	if target.Name == "" {
		target.Name = target.Label()
	}
	var cmds []tea.Cmd
	if idx := m.profileIndexByID(target.ID); idx >= 0 {
		old := m.profiles[idx]
		target.Bookmarks = old.Bookmarks
		target.LastUsed = old.LastUsed
		m.profiles[idx] = target
		if oldKey := targetKey(old); oldKey != targetKey(target) && !m.otherProfileUsesKey(oldKey, target.ID) {
			cmds = append(cmds, m.forgetCredentialCmd(old))
		}
	} else {
		if target.ID == "" {
			target.ID = config.NewProfileID()
		}
		m.profiles = append(m.profiles, target)
	}
	m.connectForm.id = target.ID
	m.connectForm.quick = false
	cmds = append(cmds, m.persist(), m.rememberCredentialCmd(target))
	return target, tea.Batch(cmds...)
}

// connectFromForm validates the form and connects. A profile is saved on the
// way — connecting from the editor is "save & connect" — but a one-off from
// the quick-connect line is not.
func (m *Model) connectFromForm() tea.Cmd {
	target, ok := m.targetFromForm()
	if !ok {
		return nil
	}
	creds := m.credentialsFromForm()
	if creds.PasswordOnly && creds.Password == "" {
		m.formError(connectFieldPassword, "password is required for password auth")
		return nil
	}
	var saveCmd tea.Cmd
	if !m.connectForm.quick {
		target, saveCmd = m.saveFormTarget(target)
	}
	m.overlay = overlayNone
	return tea.Batch(saveCmd, m.connect(target, creds))
}

// saveConnectProfile validates the form and saves it as a profile without
// connecting. The editor stays open and says so.
func (m *Model) saveConnectProfile() tea.Cmd {
	target, ok := m.targetFromForm()
	if !ok {
		return nil
	}
	target, cmd := m.saveFormTarget(target)
	m.setFormNote(toneGo, "✓ Saved", target.Label())
	m.setStatus("saved profile " + target.Label())
	return cmd
}

// deleteConnectProfile removes the profile being edited. It takes two presses,
// like every other delete: the first arms it, and says so in the editor.
func (m *Model) deleteConnectProfile() tea.Cmd {
	idx := m.profileIndexByID(m.connectForm.id)
	if idx < 0 {
		m.setFormNote(toneWarn, "! Not saved", "there is nothing to delete yet")
		return nil
	}
	label := m.profiles[idx].Label()
	if time.Now().After(m.connectForm.deleteExpiry) {
		m.connectForm.deleteExpiry = time.Now().Add(connectDeleteWindow)
		m.setFormNote(toneWarn, "! Confirm", "press ctrl+x again to delete "+label)
		return nil
	}
	cmd := m.deleteProfileAt(idx)
	m.closeConnectForm()
	m.setStatus("deleted profile " + label)
	return cmd
}

// deleteProfileAt removes profile idx, persists, and forgets its stored
// password unless another profile is for the same account. Callers guarantee
// idx is in range.
func (m *Model) deleteProfileAt(idx int) tea.Cmd {
	target := m.profiles[idx]
	m.profiles = append(m.profiles[:idx:idx], m.profiles[idx+1:]...)
	m.setStatus("deleted profile " + target.Label())
	if m.otherProfileUsesKey(targetKey(target), target.ID) {
		return m.persist()
	}
	return tea.Batch(m.persist(), m.forgetCredentialCmd(target))
}

// closeConnectForm leaves the editor: back to the connections list when it
// was opened from there, otherwise out of the overlay altogether.
func (m *Model) closeConnectForm() {
	m.connectIdentityBrowse = false
	if m.connectForm.returnToList {
		m.overlay = overlayConnections
		m.clampConnCursor()
		return
	}
	m.overlay = overlayNone
}

// connTestMsg is the outcome of a test connection. seq ties it to the request
// so a result that arrives after the form was changed or closed is dropped.
type connTestMsg struct {
	seq     int
	label   string
	err     error
	elapsed time.Duration
}

// testConnectionFromForm dials what the form describes and hangs up again,
// without saving anything or touching the live connection.
func (m *Model) testConnectionFromForm() tea.Cmd {
	if m.connectForm.testing {
		return nil
	}
	target, ok := m.targetFromForm()
	if !ok {
		return nil
	}
	creds := m.credentialsFromForm()
	if creds.PasswordOnly && creds.Password == "" {
		m.formError(connectFieldPassword, "password is required for password auth")
		return nil
	}
	if m.dialer == nil {
		m.setFormNote(toneStop, "✗ Failed", "no connection backend available")
		return nil
	}
	m.connectTestSeq++
	m.connectForm.testing = true
	m.setFormNote(toneWarn, "… Testing", target.Label())
	return testDialCmd(m.dialer, target, creds, m.connectTestSeq)
}

func testDialCmd(dialer session.Dialer, target session.Target, creds session.Credentials, seq int) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
		defer cancel()
		start := time.Now()
		conn, err := dialer.Dial(ctx, target, creds)
		elapsed := time.Since(start)
		if err == nil {
			_ = conn.Close()
		}
		return connTestMsg{seq: seq, label: target.Label(), err: err, elapsed: elapsed}
	}
}

func (m *Model) applyConnTest(msg connTestMsg) {
	if msg.seq != m.connectTestSeq {
		return
	}
	m.connectForm.testing = false
	var hostKeyErr *session.UntrustedHostKeyError
	switch {
	case msg.err == nil:
		m.setFormNote(toneGo, "✓ Connected", fmt.Sprintf("reached %s in %s", msg.label, msg.elapsed.Round(time.Millisecond)))
	case errors.As(msg.err, &hostKeyErr):
		m.setFormNote(toneWarn, "! Host key", "the server answered, but its host key is not trusted yet — connect once to review it")
	default:
		m.setFormNote(toneStop, "✗ Failed", msg.err.Error())
	}
}

// storedCredentialMsg reports the result of a credstore lookup begun by
// beginCredentialLookup. A reply whose token no longer matches
// Model.connectCredToken belongs to a form the user has since left, and is
// dropped.
type storedCredentialMsg struct {
	token    int
	password string
	ok       bool
	err      error
}

// beginCredentialLookup asks the credstore for target's password, clearing
// the form's Password/Remember fields synchronously first — so the form
// never shows a stale value while the (possibly slow: dbus, or a Keychain
// prompt) lookup is in flight — and filling them back in once the reply
// lands, via storedCredentialMsg in Update. A nil creds leaves the fields
// cleared and does nothing further.
//
// The token is monotonic across forms, never reset with them: a reply for
// profile A must not match a later form opened for profile B.
func (m *Model) beginCredentialLookup(target session.Target) tea.Cmd {
	m.connectForm.password = ""
	m.connectForm.remember = false
	m.connectCredToken++
	if m.creds == nil {
		return nil
	}
	token := m.connectCredToken
	store, key := m.creds, credentialKey(target)
	return func() tea.Msg {
		password, ok, err := store.Get(key)
		return storedCredentialMsg{token: token, password: password, ok: ok, err: err}
	}
}

// credentialSyncMsg reports the result of storing or forgetting a password,
// begun by rememberCredentialCmd or forgetCredentialCmd.
type credentialSyncMsg struct{ err error }

// rememberCredentialCmd stores or forgets target's password in the
// credstore according to the form's current Remember/Password fields. Value
// receiver, so it snapshots those fields at call time rather than reading
// them again once the returned command actually runs — the same reason
// Model.persist snapshots its config before returning.
//
// A password is shared by every profile for the same account, so declining
// to remember it only forgets it when no other profile is using it.
func (m Model) rememberCredentialCmd(target session.Target) tea.Cmd {
	if m.creds == nil || !m.connectFieldVisible(connectFieldRemember) {
		return nil
	}
	store, key := m.creds, credentialKey(target)
	remember, password := m.connectForm.remember, m.connectForm.password
	shared := m.otherProfileUsesKey(targetKey(target), target.ID)
	return func() tea.Msg {
		var err error
		switch {
		case remember && password != "":
			err = store.Set(key, password)
		case !shared:
			err = store.Delete(key)
		}
		return credentialSyncMsg{err: err}
	}
}

// forgetCredentialCmd unconditionally deletes target's stored password, for
// a deleted profile: it must not survive the profile, regardless of what
// Remember was last set to.
func (m Model) forgetCredentialCmd(target session.Target) tea.Cmd {
	if m.creds == nil {
		return nil
	}
	store, key := m.creds, credentialKey(target)
	return func() tea.Msg {
		return credentialSyncMsg{err: store.Delete(key)}
	}
}

// handleConnectKey routes keys while the editor is open. Arrows, tab and
// shift+tab move between rows; left/right and space change a picker or move
// the caret in free text; every printable key — letters included — goes into
// a free-text field, so no single letter is ever a command here. Enter moves
// to the next row, and on the last one saves and connects; ctrl+g does that
// from anywhere.
func (m *Model) handleConnectKey(msg tea.KeyMsg) tea.Cmd {
	if m.connectIdentityBrowse {
		return m.handleConnectIdentityBrowseKey(msg)
	}
	key := msg.String()
	if key != "ctrl+x" {
		m.connectForm.deleteExpiry = time.Time{}
	}
	switch key {
	case "esc":
		m.closeConnectForm()
		m.setStatus("cancelled")
	case "up", "shift+tab":
		m.moveConnectField(-1)
	case "down", "tab":
		m.moveConnectField(1)
	case "enter":
		switch m.connectField {
		case connectFieldAction:
			return m.connectFromForm()
		case connectFieldTest:
			return m.testConnectionFromForm()
		case connectFieldAdvanced:
			return m.cycleConnectChoice(1)
		}
		m.moveConnectField(1)
	case "ctrl+left", "alt+left":
		// Back to the left-hand pane. Edits are dropped, as with esc.
		m.connectIdentityBrowse = false
		m.overlay = overlayConnections
		m.clampConnCursor()
		m.setStatus("back to the list")
	case "ctrl+g", "ctrl+enter", "alt+enter":
		return m.connectFromForm()
	case "left":
		if connectChoiceField(m.connectField) {
			return m.cycleConnectChoice(-1)
		}
		m.moveConnectCursor(-1)
	case "right":
		if connectChoiceField(m.connectField) {
			return m.cycleConnectChoice(1)
		}
		m.moveConnectCursor(1)
	case " ":
		if connectChoiceField(m.connectField) {
			switch m.connectField {
			case connectFieldAction:
				return m.connectFromForm()
			case connectFieldTest:
				return m.testConnectionFromForm()
			}
			return m.cycleConnectChoice(1)
		}
		m.editConnectField(" ")
	case "ctrl+s":
		return m.saveConnectProfile()
	case "ctrl+t":
		return m.testConnectionFromForm()
	case "ctrl+x":
		return m.deleteConnectProfile()
	case "ctrl+d":
		if m.conn != nil {
			m.overlay = overlayNone
			return m.disconnect()
		}
	case "backspace":
		m.editConnectFieldBackspace()
	case "delete":
		m.editConnectFieldDelete()
	case "home", "ctrl+a":
		m.connectCursor = 0
	case "end", "ctrl+e":
		m.connectCursor = len([]rune(m.connectFieldValue(m.connectField)))
	case "ctrl+u":
		if !connectChoiceField(m.connectField) {
			m.setConnectFieldValue(m.connectField, "")
			m.connectCursor = 0
			m.connectForm.fresh[m.connectField] = false
		}
	case "ctrl+b":
		m.openConnectIdentityBrowser()
	default:
		if text := inputText(msg.Runes); text != "" && !connectChoiceField(m.connectField) {
			m.editConnectField(text)
		}
	}
	return nil
}
