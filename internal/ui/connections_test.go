package ui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/allisonhere/tideui"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"tideftp/internal/config"
	"tideftp/internal/domain"
	"tideftp/internal/fakecredstore"
	"tideftp/internal/fakefs"
	"tideftp/internal/localfs"
	"tideftp/internal/session"
)

func key(t tea.KeyType) tea.KeyMsg { return tea.KeyMsg{Type: t} }

// connectionsModel is a disconnected model holding the given saved profiles,
// with the connections list open.
func connectionsModel(t *testing.T, profiles ...session.Target) (Model, *stubDialer) {
	t.Helper()
	dialer := &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()}
	model := NewModel(localfs.New(), dialer, nil, config.Default(), nil, nil, "")
	model.width, model.height = 120, 36
	model.profiles = profiles
	model = press(t, model, runes("c"))
	if model.overlay != overlayConnections {
		t.Fatalf("c opened overlay %v, want the connections list", model.overlay)
	}
	return model, dialer
}

var (
	profWeb = session.Target{ID: "web", Name: "prod web", Protocol: "sftp", Host: "web1.example.com", Port: 22, User: "deploy"}
	profNAS = session.Target{ID: "nas", Name: "backups", Protocol: "ftp", Host: "nas.local", Port: 21, User: "bob"}
	profDev = session.Target{ID: "dev", Name: "staging", Protocol: "sftp", Host: "dev.example.com", User: "deploy"}
)

// The old picker bound d, e, n and q to commands, so a host with any of those
// in its name could not be searched for — and the form behind it closed on q.
// Search starts with "/", and from then on every printable key is text.
func TestConnectionsSearchStartsWithSlash(t *testing.T) {
	model, _ := connectionsModel(t, profWeb, profNAS)

	// Before "/", plain keys do nothing at all.
	for _, r := range "qdenjk" {
		model = press(t, model, runes(string(r)))
	}
	if model.overlay != overlayConnections || model.conns.query != "" || model.conns.searching || len(model.profiles) != 2 {
		t.Fatalf("plain keys must be inert: overlay=%v query=%q searching=%v profiles=%d",
			model.overlay, model.conns.query, model.conns.searching, len(model.profiles))
	}

	model = press(t, model, runes("/"))
	if !model.conns.searching || model.conns.query != "" {
		t.Fatalf("/ should start an empty search: %+v", model.conns)
	}
	for _, r := range "qdenjk /" {
		model = press(t, model, runes(string(r)))
	}
	if model.overlay != overlayConnections || model.conns.query != "qdenjk /" || len(model.profiles) != 2 {
		t.Fatalf("while searching every key is text: overlay=%v query=%q", model.overlay, model.conns.query)
	}

	// One esc stops searching and clears it; the next closes the list.
	model = press(t, model, key(tea.KeyEsc))
	if model.overlay != overlayConnections || model.conns.searching || model.conns.query != "" {
		t.Fatalf("first esc should only end the search: overlay=%v %+v", model.overlay, model.conns)
	}
	model = press(t, model, key(tea.KeyEsc))
	if model.overlay != overlayNone {
		t.Fatalf("second esc should close the list, overlay=%v", model.overlay)
	}
}

func TestBackspaceOnAnEmptySearchLeavesIt(t *testing.T) {
	model, _ := connectionsModel(t, profWeb)
	model = press(t, model, runes("/"))
	model = press(t, model, runes("a"))
	model = press(t, model, key(tea.KeyBackspace))
	if !model.conns.searching || model.conns.query != "" {
		t.Fatalf("backspace should delete the character first: %+v", model.conns)
	}
	model = press(t, model, key(tea.KeyBackspace))
	if model.conns.searching {
		t.Fatalf("backspace on an empty search should leave it")
	}
}

// Pasting a URL is the whole gesture: it must not need a "/" first.
func TestPastingStartsASearch(t *testing.T) {
	model, dialer := connectionsModel(t)
	model = press(t, model, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("sftp://bob@pasted.example"), Paste: true})
	if !model.conns.searching || model.conns.query != "sftp://bob@pasted.example" {
		t.Fatalf("paste did not start a search: %+v", model.conns)
	}
	model = press(t, model, key(tea.KeyEnter))
	if len(dialer.calls) != 1 || dialer.calls[0].Host != "pasted.example" {
		t.Fatalf("dials = %+v, want one to pasted.example", dialer.calls)
	}
}

func TestConnectionsListsMostRecentlyUsedFirstAndFilters(t *testing.T) {
	old, recent := profWeb, profNAS
	old.LastUsed, recent.LastUsed = 100, 200
	model, _ := connectionsModel(t, old, recent, profDev)

	rows := model.connRows()
	if len(rows) != 4 || rows[0].profile != 1 || rows[1].profile != 0 || rows[2].profile != 2 {
		t.Fatalf("row order = %+v, want most recent first, then never-used in saved order", rows)
	}

	model = press(t, model, runes("/"))
	model = press(t, model, runes("NAS bob"))
	rows = model.connRows()
	if len(rows) != 2 || rows[0].kind != connRowProfile || model.profiles[rows[0].profile].ID != "nas" {
		t.Fatalf("search rows = %+v, want just the matching profile plus the New row", rows)
	}
}

func TestConnectionsDeleteAsksFirst(t *testing.T) {
	model, _ := connectionsModel(t, profWeb, profNAS)
	model = press(t, model, key(tea.KeyDown)) // onto "backups"

	model = press(t, model, key(tea.KeyCtrlX))
	if len(model.profiles) != 2 || model.conns.confirmDeleteID != "nas" {
		t.Fatalf("ctrl+x must only ask: profiles=%d confirm=%q", len(model.profiles), model.conns.confirmDeleteID)
	}

	// Any key but enter answers no — including one that would otherwise be text.
	model = press(t, model, runes("y"))
	if len(model.profiles) != 2 || model.conns.confirmDeleteID != "" || model.conns.query != "" {
		t.Fatalf("a stray key must cancel without deleting or typing: %+v query=%q", model.profiles, model.conns.query)
	}

	model = press(t, model, key(tea.KeyCtrlX))
	model = press(t, model, key(tea.KeyEnter))
	if len(model.profiles) != 1 || model.profiles[0].ID != "web" {
		t.Fatalf("enter should delete exactly the asked-about profile: %+v", model.profiles)
	}
}

func TestParseQuickConnect(t *testing.T) {
	cases := []struct {
		in   string
		want session.Target
		ok   bool
	}{
		{"sftp://bob@host.example:2222/srv/www", session.Target{Protocol: "sftp", Host: "host.example", Port: 2222, User: "bob", StartPath: "/srv/www"}, true},
		{"bob@host.example", session.Target{Protocol: "sftp", Host: "host.example", User: "bob"}, true},
		{"ftp://anon@nas.local", session.Target{Protocol: "ftp", Host: "nas.local", User: "anon"}, true},
		{"ftps://u@h:990", session.Target{Protocol: "ftps", Host: "h", Port: 990, User: "u"}, true},
		{"ftps-implicit://u@h", session.Target{Protocol: "ftps-implicit", Host: "h", User: "u"}, true},
		{"ftp://u:secret@h", session.Target{Protocol: "ftp", Host: "h", User: "u"}, true}, // password never kept
		{"[::1]", session.Target{}, false},
		{"web", session.Target{}, false},
		{"prod web", session.Target{}, false},
		{"sftp://u@h:99999", session.Target{}, false},
		{"gopher://u@h", session.Target{}, false},
		{"", session.Target{}, false},
	}
	for _, c := range cases {
		got, ok := parseQuickConnect(c.in)
		if ok != c.ok {
			t.Errorf("parseQuickConnect(%q) ok = %v, want %v", c.in, ok, c.ok)
			continue
		}
		if ok && (got.Protocol != c.want.Protocol || got.Host != c.want.Host || got.Port != c.want.Port || got.User != c.want.User || got.StartPath != c.want.StartPath) {
			t.Errorf("parseQuickConnect(%q) = %+v, want %+v", c.in, got, c.want)
		}
	}
}

func TestQuickConnectDialsWithoutSaving(t *testing.T) {
	model, dialer := connectionsModel(t)
	model = press(t, model, runes("/"))
	model = press(t, model, runes("sftp://bob@quick.example:2222/srv"))
	model = press(t, model, key(tea.KeyEnter))

	if len(dialer.calls) != 1 {
		t.Fatalf("dial calls = %d, want 1", len(dialer.calls))
	}
	got := dialer.calls[0]
	if got.Host != "quick.example" || got.Port != 2222 || got.User != "bob" || got.StartPath != "/srv" {
		t.Fatalf("dialled %+v", got)
	}
	if len(model.profiles) != 0 {
		t.Fatalf("a quick connect must not be saved: %+v", model.profiles)
	}
}

func TestQuickConnectNeedingAPasswordStaysUnsaved(t *testing.T) {
	model, dialer := connectionsModel(t)
	model = press(t, model, runes("/"))
	model = press(t, model, runes("ftp://bob@nas.local"))
	model = press(t, model, key(tea.KeyEnter))

	if model.overlay != overlayConnect || !model.connectForm.quick || model.connectField != connectFieldPassword {
		t.Fatalf("overlay=%v quick=%v field=%v, want the editor on Password for a one-off", model.overlay, model.connectForm.quick, model.connectField)
	}
	model = press(t, model, runes("hunter2"))
	model = press(t, model, key(tea.KeyCtrlG))

	if len(dialer.calls) != 1 || dialer.creds[0].Password != "hunter2" {
		t.Fatalf("dial calls=%d creds=%+v, want one dial with the typed password", len(dialer.calls), dialer.creds)
	}
	if len(model.profiles) != 0 {
		t.Fatalf("connecting a quick connect must not save it: %+v", model.profiles)
	}
}

func TestEditingAProfileKeepsItsIdentityWhenTheHostChanges(t *testing.T) {
	web := profWeb
	web.Bookmarks = []string{"/var/www"}
	model, _ := connectionsModel(t, web)

	model = press(t, model, key(tea.KeyCtrlE))
	if model.connectForm.id != "web" {
		t.Fatalf("editor id = %q, want the profile's", model.connectForm.id)
	}
	model.focusConnectField(connectFieldHost)
	model = press(t, model, runes("moved.example.com"))
	model = press(t, model, key(tea.KeyCtrlS))

	if len(model.profiles) != 1 {
		t.Fatalf("changing the host cloned the profile: %d profiles", len(model.profiles))
	}
	got := model.profiles[0]
	if got.ID != "web" || got.Host != "moved.example.com" || len(got.Bookmarks) != 1 {
		t.Fatalf("profile after edit = %+v, want same ID, new host, bookmarks kept", got)
	}
}

func TestNewConnectionIsBlankEvenWhileConnected(t *testing.T) {
	model, _ := loadedModelWithDialer(t, &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()})
	model.profiles = []session.Target{profWeb}
	model = press(t, model, runes("c"))
	model = press(t, model, key(tea.KeyCtrlN))

	if model.overlay != overlayConnect || model.connectForm.host != "" || model.connectForm.username != "" || model.connectForm.id != "" {
		t.Fatalf("ctrl+n gave %+v, want a blank new connection", model.connectForm)
	}
}

func TestDuplicateOpensACopyAsANewProfile(t *testing.T) {
	model, _ := connectionsModel(t, profWeb)
	model = press(t, model, key(tea.KeyCtrlD))

	if model.overlay != overlayConnect || model.connectForm.id != "" {
		t.Fatalf("overlay=%v id=%q, want an unsaved copy", model.overlay, model.connectForm.id)
	}
	if model.connectForm.name != "prod web copy" || model.connectForm.host != profWeb.Host {
		t.Fatalf("copy = %+v", model.connectForm)
	}
	model = press(t, model, key(tea.KeyCtrlS))
	if len(model.profiles) != 2 || model.profiles[1].ID == "" || model.profiles[1].ID == "web" {
		t.Fatalf("saving the copy should add a profile with its own ID: %+v", model.profiles)
	}
}

// Enter walks the fields; only the last row connects, so no key but a
// deliberate one ever dials.
func TestEditorEnterAdvancesAndTheLastRowSavesAndConnects(t *testing.T) {
	model, dialer := connectionsModel(t)
	model = press(t, model, key(tea.KeyCtrlN))
	model = press(t, model, runes("homebox"))
	model = press(t, model, key(tea.KeyEnter))
	if model.connectField != connectFieldProtocol || len(dialer.calls) != 0 {
		t.Fatalf("enter on Name: field=%v dials=%d, want it to move on", model.connectField, len(dialer.calls))
	}
	model.focusConnectField(connectFieldHost)
	model = press(t, model, runes("box.example"))
	model.focusConnectField(connectFieldUsername)
	model = press(t, model, runes("bob"))
	model.focusConnectField(connectFieldAction)
	model = press(t, model, key(tea.KeyEnter))

	if len(dialer.calls) != 1 || dialer.calls[0].Host != "box.example" {
		t.Fatalf("dials = %+v, want one to box.example", dialer.calls)
	}
	if len(model.profiles) != 1 || model.profiles[0].ID == "" || model.profiles[0].Name != "homebox" {
		t.Fatalf("connecting from the editor should save the profile: %+v", model.profiles)
	}
}

func TestEditorLettersAreNeverCommands(t *testing.T) {
	model, _ := connectionsModel(t)
	model = press(t, model, key(tea.KeyCtrlN))

	model.focusConnectField(connectFieldProtocol)
	for _, r := range "qhjkl" {
		model = press(t, model, runes(string(r)))
	}
	if model.overlay != overlayConnect || model.connectField != connectFieldProtocol || model.connectForm.protocol != 0 {
		t.Fatalf("letters on a picker did something: overlay=%v field=%v protocol=%d", model.overlay, model.connectField, model.connectForm.protocol)
	}
	model = press(t, model, key(tea.KeyRight))
	if connectProtocols[model.connectForm.protocol] != "ftp" {
		t.Fatalf("right should cycle the picker, got %q", connectProtocols[model.connectForm.protocol])
	}
}

func TestEscFromTheEditorReturnsToTheList(t *testing.T) {
	model, _ := connectionsModel(t, profWeb)
	model = press(t, model, key(tea.KeyCtrlE))
	model = press(t, model, key(tea.KeyEsc))
	if model.overlay != overlayConnections {
		t.Fatalf("esc from an editor opened from the list left overlay=%v", model.overlay)
	}
}

func TestEditorDeleteAsksTwice(t *testing.T) {
	model, _ := connectionsModel(t, profWeb)
	model = press(t, model, key(tea.KeyCtrlE))
	model = press(t, model, key(tea.KeyCtrlX))
	if len(model.profiles) != 1 || model.connectForm.note == "" {
		t.Fatalf("first ctrl+x: profiles=%d note=%q, want it to ask", len(model.profiles), model.connectForm.note)
	}
	// Anything else in between disarms it.
	model = press(t, model, key(tea.KeyDown))
	model = press(t, model, key(tea.KeyCtrlX))
	if len(model.profiles) != 1 {
		t.Fatalf("an interrupted confirmation still deleted")
	}
	model = press(t, model, key(tea.KeyCtrlX))
	if len(model.profiles) != 0 || model.overlay != overlayConnections {
		t.Fatalf("second ctrl+x: profiles=%d overlay=%v, want deleted and back at the list", len(model.profiles), model.overlay)
	}
}

// Known Hosts and the FTPS settings used to be dropped on save.
func TestAdvancedSettingsSurviveSavingAndConnecting(t *testing.T) {
	model, dialer := connectionsModel(t)
	model = press(t, model, key(tea.KeyCtrlN))
	model.focusConnectField(connectFieldHost)
	model = press(t, model, runes("files.example.com"))
	model.connectForm.advanced = true
	model.focusConnectField(connectFieldKnownHosts)
	model = press(t, model, runes("/tmp/known_hosts"))
	model = press(t, model, key(tea.KeyCtrlS))

	saved := model.profiles[0]
	if saved.KnownHosts != "/tmp/known_hosts" {
		t.Fatalf("known hosts not saved: %+v", saved)
	}
	round := profilesFromConfig(profilesToConfig(model.profiles))[0]
	if round.KnownHosts != "/tmp/known_hosts" || round.ID != saved.ID {
		t.Fatalf("config round trip lost data: %+v", round)
	}

	// Opening a saved profile with a custom setting shows it rather than
	// hiding it behind the toggle.
	model = openEditor(t, model, saved)
	if !model.connectForm.advanced {
		t.Fatalf("a profile with custom advanced settings opened with them hidden")
	}

	// A direct connect from the list applies the saved settings.
	model.overlay = overlayConnections
	model.conns = connectionsState{}
	model = press(t, model, key(tea.KeyEnter))
	if len(dialer.creds) == 0 || dialer.creds[len(dialer.creds)-1].KnownHostsPath != "/tmp/known_hosts" {
		t.Fatalf("direct connect ignored the saved known_hosts: %+v", dialer.creds)
	}
}

func TestAdvancedFTPSSettingsPersist(t *testing.T) {
	model, _ := connectionsModel(t)
	model = press(t, model, key(tea.KeyCtrlN))
	model.connectForm.protocol = protocolIndex("ftps")
	model.focusConnectField(connectFieldHost)
	model = press(t, model, runes("tls.example.com"))
	model.connectForm.advanced = true
	model.focusConnectField(connectFieldFTPSCA)
	model = press(t, model, runes("/tmp/ca.pem"))
	model = press(t, model, key(tea.KeyCtrlS))
	if got := model.profiles[0]; got.FTPSCAFile != "/tmp/ca.pem" || got.FTPSInsecure {
		t.Fatalf("ftps CA not saved: %+v", got)
	}

	model.focusConnectField(connectFieldFTPSVerify)
	model = press(t, model, key(tea.KeyRight))
	model = press(t, model, key(tea.KeyCtrlS))
	if got := model.profiles[0]; !got.FTPSInsecure || got.FTPSCAFile != "" {
		t.Fatalf("switching to insecure should save that and drop the moot CA: %+v", got)
	}
}

// A lookup started for one form must never fill in another. The token used to
// restart with each form, so a late reply for profile A matched profile B's.
func TestStalePasswordLookupDoesNotFillALaterForm(t *testing.T) {
	store := fakecredstore.New()
	dialer := &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()}
	model := NewModel(localfs.New(), dialer, nil, config.Default(), nil, store, "")
	model.width, model.height = 120, 36
	if err := store.Set(credentialKey(profNAS), "nas-secret"); err != nil {
		t.Fatal(err)
	}

	cmd := model.openConnectFormFor(profNAS, connectFieldPassword) // lookup in flight
	reply := cmd()
	model.overlay = overlayNone
	model.openConnectFormFor(profWeb, connectFieldName) // a different form, with its own lookup
	updated, _ := model.Update(reply)
	model = updated.(Model)

	if model.connectForm.password != "" {
		t.Fatalf("a reply for the first form filled the second: password = %q", model.connectForm.password)
	}
}

func TestTestConnectionReportsWithoutSavingOrDisturbingTheSession(t *testing.T) {
	model, dialer := loadedModelWithDialer(t, &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()})
	live := model.conn
	model = openEditor(t, model, session.Target{Protocol: "sftp", Host: "probe.example", User: "bob"})

	before := len(dialer.calls)
	model = press(t, model, key(tea.KeyCtrlT))
	if len(dialer.calls) != before+1 || dialer.calls[before].Host != "probe.example" {
		t.Fatalf("test dials = %+v", dialer.calls)
	}
	if model.connectForm.noteTone != toneGo || model.connectForm.note == "" || model.connectForm.testing {
		t.Fatalf("after a good test: note=%q tone=%v testing=%v", model.connectForm.note, model.connectForm.noteTone, model.connectForm.testing)
	}
	if len(model.profiles) != 0 || model.conn != live {
		t.Fatalf("a test must not save or replace the live connection")
	}

	dialer.err = errors.New("connection refused")
	model = press(t, model, key(tea.KeyCtrlT))
	if model.connectForm.noteTone != toneStop {
		t.Fatalf("a failed test should say so in red: %q", model.connectForm.note)
	}
}

func TestStaleTestResultIsIgnored(t *testing.T) {
	model, _ := connectionsModel(t)
	model = press(t, model, key(tea.KeyCtrlN))
	model.connectTestSeq = 5
	model.applyConnTest(connTestMsg{seq: 4, label: "old", err: errors.New("boom")})
	if model.connectForm.note != "" {
		t.Fatalf("a result for an older test changed the form: %q", model.connectForm.note)
	}
}

func TestConnectingStampsLastUsed(t *testing.T) {
	model, _ := connectionsModel(t, profWeb)
	model = press(t, model, key(tea.KeyEnter))
	if !model.connected() {
		t.Fatalf("did not connect")
	}
	if model.profiles[0].LastUsed == 0 {
		t.Fatalf("a successful connect should stamp the profile's last-used time")
	}
}

func TestSSHConfigImportAddsOnlyNewHosts(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config")
	body := "Host prod\n  HostName prod.example.com\n  User deploy\n  Port 2200\n  IdentityFile ~/.ssh/prod_key\n\nHost web\n  HostName web1.example.com\n  User deploy\n\nHost *\n  ServerAliveInterval 30\n"
	if err := os.WriteFile(cfgPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	model, _ := connectionsModel(t, profWeb) // "web" is already saved (same account)
	model.sshConfigPath = cfgPath
	model = press(t, model, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("i"), Alt: true})

	imp := model.conns.imp
	if imp == nil || len(imp.entries) != 2 {
		t.Fatalf("import picker = %+v, want the two concrete hosts", imp)
	}
	if imp.entries[0].exists || !imp.entries[0].selected || !imp.entries[1].exists || imp.entries[1].selected {
		t.Fatalf("preselection wrong: %+v", imp.entries)
	}

	model = press(t, model, key(tea.KeyEnter))
	if model.conns.imp != nil || len(model.profiles) != 2 {
		t.Fatalf("after import: picker=%v profiles=%d, want 2", model.conns.imp, len(model.profiles))
	}
	got := model.profiles[1]
	if got.Name != "prod" || got.Host != "prod.example.com" || got.Port != 2200 || got.User != "deploy" || got.ID == "" {
		t.Fatalf("imported profile = %+v", got)
	}
	if filepath.Base(got.IdentityFile) != "prod_key" {
		t.Fatalf("identity file not imported: %q", got.IdentityFile)
	}
}

// A password is shared by every profile for the same account, so removing one
// profile must not take it away from the other.
func TestDeletingOneOfTwoProfilesForAnAccountKeepsItsPassword(t *testing.T) {
	store := fakecredstore.New()
	dialer := &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()}
	model := NewModel(localfs.New(), dialer, nil, config.Default(), nil, store, "")
	a := profNAS
	b := profNAS
	b.ID, b.Name, b.StartPath = "nas2", "backups (archive)", "/archive"
	model.profiles = []session.Target{a, b}
	if err := store.Set(credentialKey(a), "pw"); err != nil {
		t.Fatal(err)
	}

	model = settle(t, model, model.deleteProfileAt(0))
	if _, ok, _ := store.Get(credentialKey(b)); !ok {
		t.Fatalf("deleting one profile removed the password the other still uses")
	}
	model = settle(t, model, model.deleteProfileAt(0))
	if _, ok, _ := store.Get(credentialKey(b)); ok {
		t.Fatalf("the password should go with the last profile that used it")
	}
}

// overlayLines renders the open overlay on its own and returns its lines,
// ANSI stripped.
func overlayLines(t *testing.T, m Model) []string {
	t.Helper()
	renderer := tideui.NewRenderer(m.theme, tideui.StyleOptions{Density: m.density, PaneCorners: tideui.RoundCorners, ModalShadow: m.shadow})
	overlay := m.renderOverlay(renderer)
	if overlay == nil {
		t.Fatalf("no overlay rendered for %v", m.overlay)
	}
	return strings.Split(ansi.Strip(overlay.Content), "\n")
}

// The manager keeps one height whatever it is showing, so the panel does not
// jump as you move between rows, open the editor, or an error appears.
func TestManagerHeightNeverChanges(t *testing.T) {
	for name, width := range map[string]int{"split": 130, "single column": 90} {
		t.Run(name, func(t *testing.T) {
			model, _ := connectionsModel(t, profWeb, profNAS)
			model.width, model.height = width, 40
			want := -1
			check := func(label string, m Model) {
				t.Helper()
				got := len(overlayLines(t, m))
				if want == -1 {
					want = got
				}
				if got != want {
					t.Errorf("%s: overlay is %d lines, want %d like every other state", label, got, want)
				}
			}

			check("list, first row", model)
			check("list, New row", press(t, model, key(tea.KeyEnd)))
			searching := press(t, model, runes("/"))
			check("list, searching", searching)
			check("list, no matches", press(t, searching, runes("zzzz")))
			check("list, quick connect", press(t, searching, runes("sftp://u@h")))
			check("list, delete prompt", press(t, model, key(tea.KeyCtrlX)))
			picking := model
			picking.conns.imp = &sshImport{path: "~/.ssh/config", entries: []sshImportEntry{{target: profWeb}, {target: profNAS}}}
			check("ssh import picker", picking)

			editor := press(t, model, key(tea.KeyCtrlE))
			check("editor, sftp key auth", editor)
			sftpPass := editor
			sftpPass.connectForm.auth = authIndex(session.AuthPassword)
			sftpPass.connectForm.advanced = true
			check("editor, sftp password with advanced open", sftpPass)
			ftp := editor
			ftp.connectForm.protocol = protocolIndex("ftp")
			check("editor, ftp", ftp)
			failed := sftpPass
			failed.setFormNote(toneStop, "✗ Failed", strings.Repeat("dial tcp: lookup nowhere.example: no such host. ", 4))
			check("editor, long error", failed)
		})
	}
}

// The highlight is in exactly one place: the list while browsing, the form
// while editing. In the split layout those are the two columns.
func TestHighlightFollowsTheFocusedPane(t *testing.T) {
	model, _ := connectionsModel(t, profWeb)
	model.width, model.height = 130, 40

	column := func(lines []string) (rail, separator int) {
		t.Helper()
		rails := 0
		rail, separator = -1, -1
		for _, line := range lines {
			runes := []rune(line)
			for i, r := range runes {
				if r == '▌' {
					rails++
					rail = i
				}
			}
			if strings.Contains(line, "to search") {
				seen := 0
				for i, r := range runes {
					if r == '│' {
						if seen++; seen == 2 {
							separator = i
						}
					}
				}
			}
		}
		if rails != 1 {
			t.Fatalf("%d highlighted rows, want exactly 1:\n%s", rails, strings.Join(lines, "\n"))
		}
		return rail, separator
	}

	rail, separator := column(overlayLines(t, model))
	if separator < 0 || rail > separator {
		t.Fatalf("browsing: highlight at column %d, separator at %d, want it in the list on the left", rail, separator)
	}

	editor := press(t, model, key(tea.KeyCtrlE))
	rail, separator = column(overlayLines(t, editor))
	if rail < separator {
		t.Fatalf("editing: highlight at column %d, separator at %d, want it in the form on the right", rail, separator)
	}
}

// Left and right move focus between the two panes: right opens the editor for
// the highlighted row, ctrl+left (or alt+left) comes back to the same row.
func TestArrowsMoveFocusBetweenTheListAndTheEditor(t *testing.T) {
	model, _ := connectionsModel(t, profWeb, profNAS)
	model = press(t, model, key(tea.KeyDown)) // "backups"

	model = press(t, model, key(tea.KeyRight))
	if model.overlay != overlayConnect || model.connectForm.id != "nas" || !model.connectForm.returnToList {
		t.Fatalf("right: overlay=%v id=%q, want the editor for the highlighted row", model.overlay, model.connectForm.id)
	}

	// Left inside the form is the caret and the pickers, so it must not leave.
	model = press(t, model, key(tea.KeyLeft))
	if model.overlay != overlayConnect {
		t.Fatalf("plain left must stay in the form, overlay=%v", model.overlay)
	}

	for _, back := range []tea.KeyMsg{key(tea.KeyCtrlLeft), {Type: tea.KeyLeft, Alt: true}} {
		editor := model
		editor = press(t, editor, back)
		if editor.overlay != overlayConnections || editor.conns.cursor != 1 {
			t.Fatalf("%v: overlay=%v cursor=%d, want the list on the same row", back, editor.overlay, editor.conns.cursor)
		}
		again := press(t, editor, key(tea.KeyRight))
		if again.overlay != overlayConnect || again.connectForm.id != "nas" {
			t.Fatalf("right after coming back: overlay=%v id=%q", again.overlay, again.connectForm.id)
		}
	}
}

// ctrl+i is tab to a terminal, so import is alt+i. It must work from the list
// and must not be typed into the search.
func TestAltIStartsTheImportAndIsNotSearchText(t *testing.T) {
	model, _ := connectionsModel(t, profWeb)
	model = press(t, model, runes("/"))
	updated, cmd := model.updateKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("i"), Alt: true})
	got := updated.(Model)
	if cmd == nil || got.conns.query != "" || got.overlay != overlayConnections {
		t.Fatalf("alt+i: cmd=%v query=%q overlay=%v, want the import to start and nothing typed", cmd != nil, got.conns.query, got.overlay)
	}
}

func TestPillKeyText(t *testing.T) {
	for in, want := range map[string]string{
		"enter": "Enter", "esc": "Esc", "ctrl+e": "^E", "ctrl+←": "^←", "alt+i": "⌥I", "/": "/", "↑/↓": "↑/↓",
	} {
		if got := pillKeyText(in, false); got != want {
			t.Errorf("pillKeyText(%q) = %q, want %q", in, got, want)
		}
	}
	if got := pillKeyText("ctrl+e", true); got != "ctrl+e" {
		t.Errorf("plain terminals should keep the key as written, got %q", got)
	}
}

// The test result is a pill you can read at a glance: green when the server
// was reached, red when it was not.
func TestTestResultsAreGreenAndRed(t *testing.T) {
	previous := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(previous)

	render := func(m Model) string {
		renderer := tideui.NewRenderer(m.theme, tideui.StyleOptions{Density: m.density, PaneCorners: tideui.RoundCorners, ModalShadow: m.shadow})
		overlay := m.renderOverlay(renderer)
		if overlay == nil {
			t.Fatal("no overlay")
		}
		return overlay.Content
	}
	// #70C68E and #DD6A6A, give or take the rounding the terminal color
	// conversion applies.
	green := regexp.MustCompile(`48;2;11[12];19[78];14[12]`)
	red := regexp.MustCompile(`48;2;22[01];10[56];10[56]`)

	model, _ := connectionsModel(t)
	model = press(t, model, key(tea.KeyCtrlN))
	model.applyConnTest(connTestMsg{seq: model.connectTestSeq, label: "box", elapsed: 42 * time.Millisecond})
	ok := render(model)
	if !green.MatchString(ok) || red.MatchString(ok) {
		t.Fatalf("a good test should be a green pill and no red:\n%q", ok)
	}
	if !strings.Contains(ansi.Strip(ok), "Connected") || !strings.Contains(ansi.Strip(ok), "42ms") {
		t.Fatalf("the green pill should say what happened:\n%s", ansi.Strip(ok))
	}

	model.applyConnTest(connTestMsg{seq: model.connectTestSeq, label: "box", err: errors.New("connection refused")})
	bad := render(model)
	if !red.MatchString(bad) {
		t.Fatalf("a failed test should be a red pill:\n%s", ansi.Strip(bad))
	}
	if green.MatchString(bad) {
		t.Fatalf("a failed test should not show a green pill:\n%s", ansi.Strip(bad))
	}
	if !strings.Contains(ansi.Strip(bad), "connection refused") {
		t.Fatalf("the red pill should carry the error:\n%s", ansi.Strip(bad))
	}
}

// The footer's keys are pills, with connecting tinted green and backing out
// tinted red. They are padded blocks by default, which need no special font;
// rounded ends are opt-in, and plain terminals fall back to brackets.
func TestFooterKeysArePills(t *testing.T) {
	model, _ := connectionsModel(t, profWeb)
	square := strings.Join(overlayLines(t, model), "\n")
	for _, want := range []string{" Enter ", " Esc ", "Connect", "Close", " ⌥I ", "Import", " ^N ", "New"} {
		if !strings.Contains(square, want) {
			t.Errorf("footer is missing %q:\n%s", want, square)
		}
	}
	if strings.ContainsAny(square, "\ue0b6\ue0b4") {
		t.Errorf("the default pills must not need a Powerline font:\n%s", square)
	}

	model.pillRound = true
	round := strings.Join(overlayLines(t, model), "\n")
	if !strings.Contains(round, "\ue0b6Enter\ue0b4") {
		t.Errorf("round pills should have caps:\n%s", round)
	}

	model.showIcons = false
	plain := strings.Join(overlayLines(t, model), "\n")
	if strings.ContainsAny(plain, "\ue0b6\ue0b4") || !strings.Contains(plain, "[enter]") {
		t.Errorf("plain footer should use bracketed keys:\n%s", plain)
	}
}

// Round and square pills are the same width, so switching never moves the
// layout.
func TestPillEndsTakeTheSameWidth(t *testing.T) {
	model, _ := connectionsModel(t, profWeb)
	renderer := tideui.NewRenderer(model.theme, tideui.StyleOptions{Density: model.density, PaneCorners: tideui.RoundCorners, ModalShadow: model.shadow})
	p := model.pillPaletteFor(renderer)
	for _, tone := range []pillTone{toneNeutral, toneGo, toneStop, toneWarn} {
		square := lipgloss.Width(p.keyPill("^X", tone))
		result := lipgloss.Width(p.resultPill("✓ OK", tone))
		p.round = true
		if got := lipgloss.Width(p.keyPill("^X", tone)); got != square {
			t.Errorf("tone %v: round key pill is %d wide, square is %d", tone, got, square)
		}
		if got := lipgloss.Width(p.resultPill("✓ OK", tone)); got != result {
			t.Errorf("tone %v: round result pill is %d wide, square is %d", tone, got, result)
		}
		p.round = false
	}
}

func TestTestConnectionIsARowToo(t *testing.T) {
	model, dialer := connectionsModel(t)
	model = press(t, model, key(tea.KeyCtrlN))
	model.focusConnectField(connectFieldHost)
	model = press(t, model, runes("probe.example"))
	model.focusConnectField(connectFieldTest)
	before := len(dialer.calls)
	model = press(t, model, key(tea.KeyEnter))
	if len(dialer.calls) != before+1 || model.connectForm.noteTone != toneGo {
		t.Fatalf("enter on the Test row: dials=%d tone=%v, want a green result", len(dialer.calls)-before, model.connectForm.noteTone)
	}
}

// The dot in the top bar's upper right says where the connection stands: green
// connected, yellow connecting, red failed, dim when there is none.
func TestTopBarConnectionDot(t *testing.T) {
	previous := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(previous)

	green := regexp.MustCompile(`38;2;11[12];19[78];14[12]`)
	yellow := regexp.MustCompile(`38;2;25[2-5];20[78];9[4-7]`)
	red := regexp.MustCompile(`38;2;22[01];10[56];10[56]`)

	topbar := func(m Model) string {
		renderer := tideui.NewRenderer(m.theme, tideui.StyleOptions{Density: m.density, PaneCorners: tideui.RoundCorners, ModalShadow: m.shadow})
		return m.renderTopbar(renderer)
	}

	connected, _ := loadedModelWithDialer(t, &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()})
	connecting := connected
	connecting.state = connConnecting
	failed := connected
	failed.state = connFailed
	none := droppedModel(t)

	for name, tc := range map[string]struct {
		m       Model
		g, y, r bool
	}{
		"connected":  {connected, true, false, false},
		"connecting": {connecting, false, true, false},
		"failed":     {failed, false, false, true},
		"none":       {none, false, false, false},
	} {
		bar := topbar(tc.m)
		if green.MatchString(bar) != tc.g || yellow.MatchString(bar) != tc.y || red.MatchString(bar) != tc.r {
			t.Errorf("%s: green=%v yellow=%v red=%v, want %v/%v/%v", name, green.MatchString(bar), yellow.MatchString(bar), red.MatchString(bar), tc.g, tc.y, tc.r)
		}
		plain := ansi.Strip(bar)
		if strings.Contains(plain, "\n") || lipgloss.Width(plain) != tc.m.width {
			t.Errorf("%s: top bar is %d wide over %d lines, want exactly %d on one", name, lipgloss.Width(plain), strings.Count(plain, "\n")+1, tc.m.width)
		}
		if !strings.HasSuffix(strings.TrimRight(plain, " "), "●") {
			t.Errorf("%s: the dot should be the last thing on the line: %q", name, plain)
		}
	}
}

// The status dot in the connection dialog's card is the top bar's dot, per
// profile: green connected, yellow connecting, red failed, dim for a profile
// that is not the one in play.
func TestCardStatusDotMatchesTheTopBarDot(t *testing.T) {
	previous := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(previous)

	green := regexp.MustCompile(`38;2;11[12];19[78];14[12]`)
	yellow := regexp.MustCompile(`38;2;25[2-5];20[78];9[4-7]`)
	red := regexp.MustCompile(`38;2;22[01];10[56];10[56]`)

	base, _ := loadedModelWithDialer(t, &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()})
	inPlay := testTarget
	inPlay.ID = "t1"
	base.profiles = []session.Target{inPlay, profNAS}
	base.width, base.height = 130, 40
	base = press(t, base, runes("c"))

	card := func(m Model) string {
		renderer := tideui.NewRenderer(m.theme, tideui.StyleOptions{Density: m.density, PaneCorners: tideui.RoundCorners, ModalShadow: m.shadow})
		overlay := m.renderOverlay(renderer)
		// The card's title row shares a line with the search prompt.
		for _, line := range strings.Split(overlay.Content, "\n") {
			if strings.Contains(ansi.Strip(line), "to search") {
				return line
			}
		}
		t.Fatalf("no card title row in:\n%s", ansi.Strip(overlay.Content))
		return ""
	}

	connecting := base
	connecting.state = connConnecting
	failed := base
	failed.state = connFailed
	notInPlay := press(t, base, key(tea.KeyDown)) // "backups", which is not the connection in play

	for name, tc := range map[string]struct {
		m       Model
		g, y, r bool
		word    string
	}{
		"connected":     {base, true, false, false, "connected"},
		"connecting":    {connecting, false, true, false, "connecting"},
		"failed":        {failed, false, false, true, "failed"},
		"other profile": {notInPlay, false, false, false, "not connected"},
	} {
		line := card(tc.m)
		if green.MatchString(line) != tc.g || yellow.MatchString(line) != tc.y || red.MatchString(line) != tc.r {
			t.Errorf("%s: green=%v yellow=%v red=%v, want %v/%v/%v", name, green.MatchString(line), yellow.MatchString(line), red.MatchString(line), tc.g, tc.y, tc.r)
		}
		if !strings.Contains(ansi.Strip(line), tc.word) {
			t.Errorf("%s: the card should say %q: %q", name, tc.word, ansi.Strip(line))
		}
		// The dot must carry the panel's background, so nothing after it falls
		// back to the terminal's.
		if !strings.Contains(line, "48;2;") {
			t.Errorf("%s: the dot has no background of its own: %q", name, line)
		}
	}
}

// During a transfer the top bar's dot becomes an arrow for the direction, and
// pulses between two greens; it goes back to the dot when nothing is moving.
func TestTopBarDotShowsTransferDirection(t *testing.T) {
	previous := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(previous)

	model, _ := loadedModelWithDialer(t, &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()})
	renderer := tideui.NewRenderer(model.theme, tideui.StyleOptions{Density: model.density, PaneCorners: tideui.RoundCorners, ModalShadow: model.shadow})
	now := time.Unix(1_700_000_000, 0)
	dot := func(m Model, at time.Time) string { return m.connectionDot(renderer, at) }
	with := func(transfers ...domain.Transfer) Model {
		m := model
		m.transfers = transfers
		return m
	}
	active := func(d domain.TransferDirection) domain.Transfer {
		return domain.Transfer{ID: int(d) + 1, Direction: d, Status: domain.Active}
	}

	for name, tc := range map[string]struct {
		m    Model
		want string
	}{
		"idle":      {with(), "●"},
		"queued":    {with(domain.Transfer{ID: 1, Direction: domain.Upload, Status: domain.Queued}), "●"},
		"finished":  {with(domain.Transfer{ID: 1, Direction: domain.Upload, Status: domain.Done}), "●"},
		"uploading": {with(active(domain.Upload)), "▲"},
		"download":  {with(active(domain.Download)), "▼"},
		"both":      {with(active(domain.Upload), active(domain.Download)), "⇅"},
	} {
		if got := ansi.Strip(dot(tc.m, now)); got != " "+tc.want+" " {
			t.Errorf("%s: dot = %q, want %q", name, got, " "+tc.want+" ")
		}
	}

	// A connection that is not healthy keeps its own color and the plain dot,
	// whatever is in the queue.
	failed := with(active(domain.Upload))
	failed.state = connFailed
	if got := ansi.Strip(dot(failed, now)); got != " ● " {
		t.Errorf("failed with an active transfer: dot = %q, want the plain dot", got)
	}

	// It pulses: the green differs across the period and never leaves green.
	uploading := with(active(domain.Upload))
	seen := map[string]bool{}
	for ms := 0; ms < int(transferPulsePeriod.Milliseconds()); ms += 100 {
		out := dot(uploading, time.UnixMilli(1_700_000_000_000+int64(ms)))
		seen[out] = true
		if !strings.Contains(out, "38;2;") {
			t.Fatalf("no color in %q", out)
		}
		if got := ansi.Strip(out); lipgloss.Width(got) != 3 {
			t.Fatalf("the arrow changed the dot's width: %q", got)
		}
	}
	if len(seen) < 4 {
		t.Errorf("the arrow only took %d distinct colors over a period, want it to pulse", len(seen))
	}
	for c := range seen {
		var r, g, b int
		i := strings.Index(c, "38;2;")
		if _, err := fmt.Sscanf(c[i:], "38;2;%d;%d;%d", &r, &g, &b); err != nil || g <= r || g <= b {
			t.Errorf("%q is not green (r=%d g=%d b=%d)", c, r, g, b)
		}
	}

	// Without icons it falls back to ASCII.
	plain := uploading
	plain.showIcons = false
	if got := ansi.Strip(dot(plain, now)); got != " ^ " {
		t.Errorf("ascii upload arrow = %q, want ' ^ '", got)
	}
}
