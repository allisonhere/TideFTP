package ui

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"time"

	"github.com/allisonhere/tideui"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"tideftp/internal/about"
	"tideftp/internal/config"
	"tideftp/internal/connect"
	"tideftp/internal/credstore"
	"tideftp/internal/domain"
	"tideftp/internal/notify"
	"tideftp/internal/session"
	"tideftp/internal/transfer"
	"tideftp/internal/update"
	"tideftp/internal/vfs"
)

type focusPane int

const (
	focusLocal focusPane = iota
	focusRemote
	focusQueue
)

type bottomTab int

const (
	tabQueue bottomTab = iota
	tabFailed
	tabHistory
	tabLog
	tabStats
)

type overlayMode int

const (
	overlayNone overlayMode = iota
	overlayHelp
	overlayConnect
	overlayConflict
	overlayTheme
	overlayPreflight
	overlayScanning
	overlayRecovery
	overlaySettings
	overlayHostKey
	overlayCommandPalette
	overlayFileAction
	overlayConnections
	overlayPreview
	overlaySync
	overlayQuitConfirm
	overlayUpdate
	overlayBookmarks
	overlayTransferLab
	overlayAbout
	overlayChangelog
)

// paneID names a file pane for listing requests. It is deliberately separate
// from focusPane: a listing can land in a pane that is not focused.
type paneID int

const (
	paneLocal paneID = iota
	paneRemote
	paneIdentity
)

func (p paneID) String() string {
	if p == paneLocal {
		return "local"
	}
	if p == paneIdentity {
		return "identity"
	}
	return "remote"
}

// listingKind says what to do with the cursor and selection when a listing
// arrives. Walking into a directory starts fresh; re-reading the directory you
// are already in must not move the cursor or drop what is selected.
type listingKind int

const (
	listingNavigate listingKind = iota
	listingRefresh
)

// connState is where the remote side of the app currently stands. The local
// pane works in every one of these states; only the remote pane and the
// transfer queue depend on a live connection.
type connState int

const (
	connDisconnected connState = iota
	connConnecting
	connConnected
	connFailed
)

func (c connState) String() string {
	switch c {
	case connConnecting:
		return "connecting"
	case connConnected:
		return "connected"
	case connFailed:
		return "failed"
	default:
		return "disconnected"
	}
}

// connectedMsg carries a live connection back to the UI goroutine.
type connectedMsg struct {
	target session.Target
	conn   session.Conn
}

// connectFailedMsg reports a connect attempt that never opened.
type connectFailedMsg struct {
	target session.Target
	creds  session.Credentials
	err    error
}

// disconnectedMsg reports a connection that has ended: err is nil when the
// user asked for it, and the reason when the server went away.
type disconnectedMsg struct {
	conn session.Conn
	err  error
}

// listingMsg is the reply to one List request.
type listingMsg struct {
	pane    paneID
	token   int
	kind    listingKind
	path    string
	entries []domain.Entry
	err     error
}

type fileActionKind int

const (
	fileActionMkdir fileActionKind = iota
	fileActionRename
	fileActionDelete
	// fileActionRenameForce is a rename that has already been refused once
	// because the target name is taken; confirming it deletes that target
	// first. It is only ever reached from the fileActionMsg handler.
	fileActionRenameForce
	// fileActionChmod changes the permission bits of every entry in
	// prompt.entries to the octal mode typed into prompt.text.
	fileActionChmod
)

type fileActionPrompt struct {
	kind    fileActionKind
	pane    paneID
	text    string
	cursor  int
	oldName string
	entries []domain.Entry
	// scan is the count of everything a confirmed delete would remove, for
	// kind fileActionDelete over a selection that includes a folder. Nil for
	// every other kind, and for a delete of plain files where the listing
	// already has the numbers.
	scan *deleteScan
}

type fileActionMsg struct {
	kind    fileActionKind
	pane    paneID
	err     error
	oldName string // rename: the source name, carried through to a force retry
	newName string // rename: the target name
}

type filePane struct {
	title      string
	path       string
	entries    []domain.Entry
	cursor     int
	offset     int
	showHidden bool
	selected   map[string]bool

	// filter narrows the visible listing to entries whose name matches a
	// query — a glob when the query carries glob metacharacters, otherwise a
	// case-insensitive substring. allEntries is the full listing; entries is
	// the filtered view the rest of the UI reads, so cursor, selection,
	// rendering, and the mouse hit-test need no filter-awareness at all.
	// filtering is true only while the query is being typed; filter can stay
	// set after that, with the input closed. Both are per-directory and are
	// dropped when the pane walks somewhere new.
	allEntries []domain.Entry
	filter     string
	filtering  bool

	// sortKey and sortDesc order allEntries (and so, after filtering,
	// entries) — see sort.go. They persist across navigation, unlike the
	// filter, and their startup value comes from config. A pane can be
	// re-sorted independently of the other.
	sortKey  sortKey
	sortDesc bool

	// requestToken is the id of the most recent listing request. Replies
	// carrying an older token are stale — two quick Enter presses put two
	// listings in flight, and the slower one must not overwrite the newer
	// directory — so they are dropped.
	requestToken int
	// loading is set while a listing is in flight, and pendingPath is the
	// directory being loaded. The pane keeps showing its current contents
	// until the reply lands, so a failed listing changes nothing.
	loading     bool
	pendingPath string
}

// beginRequest marks the pane as waiting for dirPath and returns the token the
// reply must carry to be accepted.
func (p *filePane) beginRequest(dirPath string) int {
	p.requestToken++
	p.loading = true
	p.pendingPath = dirPath
	return p.requestToken
}

// displayPath is what the pane header shows: the directory being loaded while
// a request is in flight, otherwise the one on screen.
func (p filePane) displayPath() string {
	if p.loading && p.pendingPath != "" {
		return p.pendingPath
	}
	return p.path
}

type Model struct {
	width, height int
	focus         focusPane
	overlay       overlayMode
	about         about.Model // the About screen; live only while overlayAbout is open

	local   filePane
	remote  filePane
	localFS vfs.FS

	// Everything below is valid only while state is connConnected. remoteFS
	// and engine come from conn and are cleared with it, so that a dropped
	// connection cannot leave a stale adapter wired into the UI.
	dialer  session.Dialer
	targets []session.Target
	target  session.Target

	// profiles are the user's saved connection targets, loaded from config on
	// startup and listed by the connections manager. They are
	// distinct from targets: targets is what to auto-connect to at startup
	// (from --host or the demo adapter), profiles is what the user chose to
	// keep for later.
	profiles []session.Target

	// Connection editor state, editable while the connect overlay is open.
	connectForm           connectFormValue
	connectField          connectField
	connectCursor         int
	connectIdentityBrowse bool
	connectIdentityPane   filePane
	// connectCredToken and connectTestSeq only ever grow, across forms: a
	// password lookup or test connection started for one form must never be
	// mistaken for the answer to a later one.
	connectCredToken int
	connectTestSeq   int
	// conns is the connections list's state. sshConfigPath overrides where
	// "import from ssh config" reads; empty means ~/.ssh/config.
	conns         connectionsState
	sshConfigPath string
	// localBookmarks are the local pane's saved directories. Remote bookmarks
	// ride on the matching profile in m.profiles, but the local list belongs
	// to no server, so it is held whole here — snapshotConfig rebuilds the
	// entire config from model fields, and a config field with nothing behind
	// it is zeroed on the next save (see the note on `updates`).
	localBookmarks []string
	// bookmarkPane is the pane the open picker acts on, captured when it
	// opens so a focus change cannot move the target underneath it.
	bookmarkPane   paneID
	bookmarkCursor int
	// bookmarkDeleteIndex and bookmarkDeleteExpiry arm a two-press delete,
	// like the connect editor's ctrl+x does.
	bookmarkDeleteIndex  int
	bookmarkDeleteExpiry time.Time
	commandQuery         string
	commandCursor        int
	transferLab          bool
	labCursor            int
	fileAction           *fileActionPrompt
	pendingEdit          *pendingEdit
	preview              *previewState
	imageTempPaths       []string
	editorSetting        string
	// verifyChecksums re-reads both ends of every completed transfer and
	// compares SHA-256 sums (see verify.go). Off by default: it doubles the
	// bytes a transfer costs.
	verifyChecksums bool
	// autoReconnect redials after a connection drops on its own (see
	// reconnect.go). reconnect holds the campaign in progress, nil the rest
	// of the time, and reconnectToken retires a superseded one's timers.
	autoReconnect               bool
	recoverInterruptedTransfers bool
	// notifyOnComplete raises a desktop notification when the queue drains
	// (see notify.go). notifyPending is armed by a finished transfer and
	// consumed by the announcement; notifier is the seam tests replace.
	notifyOnComplete bool
	notifyPending    bool
	notifier         func(title, body string) error
	// checkConnectivity probes the link when transfers fail back to back (see
	// connectivity.go). It is independent of auto-reconnect: it can hold a
	// queue on a connection that has not dropped yet.
	checkConnectivity bool
	recoverySummary   *recoverySummary
	reconnect         *reconnectState
	reconnectToken    int
	// connectivity tracks the probe held while the queue is paused on a
	// suspected outage, and transferFailureStreak counts transfers that have
	// failed back to back since the last success.
	connectivity          connectivityState
	connectivityToken     int
	transferFailureStreak int
	// lastCreds are the credentials of the most recent connect attempt,
	// kept so an auto-reconnect can redial with them. In memory only, and
	// for the same lifetime as the connect form's own copy of a password —
	// nothing here is ever written to disk.
	lastCreds  session.Credentials
	helpQuery  string
	helpOffset int

	// changelogOffset is the first visible line of the changelog overlay;
	// changelogReturn is the overlay esc goes back to (Settings or none).
	changelogOffset int
	changelogReturn overlayMode

	conn     session.Conn
	remoteFS vfs.FS
	engine   transfer.Engine
	state    connState
	connErr  error

	transfers      []domain.Transfer
	nextTransferID int
	// queueBatchStartID identifies the transfers belonging to the current
	// draining batch, including ones that have already completed. Keeping
	// those rows in the aggregate denominator prevents Queue progress from
	// jumping backward as parallel files finish.
	queueBatchStartID int
	queueBatchActive  bool
	maxParallel       int
	scanFileLimit     int // 0 = unlimited
	scanWorkers       int // folders listed at once by a scan
	bottomTab         bottomTab
	bottomOffset      int
	// bottomCursor selects one row within the current bottom-pane tab's
	// transfers, the target for a contextual x (cancel)/R (retry). It has
	// no meaning on tabLog, which is plain scrolling text with no rows to
	// select.
	bottomCursor int
	// preflight holds the result of walking a folder queued for transfer,
	// while overlayPreflight (no conflicts, just a folder summary) or
	// overlayConflict (some files already exist at their destination) is
	// asking the user to confirm it. Nil the rest of the time.
	preflight *preflightScan
	// scanActivity keeps the otherwise invisible preflight/counting phase
	// visible while a recursive transfer or delete is being inspected.
	scanActivity *scanActivity
	scanEvents   <-chan tea.Msg
	scanCancel   context.CancelFunc
	scanToken    int
	// sync holds a computed directory-mirror plan while overlaySync asks the
	// user to confirm it (see sync.go). Nil the rest of the time.
	sync *syncPlan
	// sessionConflictPolicy is set by the conflict overlay's "apply &
	// remember" key. Once set, a future conflicting batch resolves with it
	// automatically instead of prompting again. In-memory only — matches
	// "this session" literally, and resets on restart.
	sessionConflictPolicy *conflictPolicy
	// defaultConflictPolicy is the persisted Settings choice; nil means ask.
	// The session policy, when set, wins over it.
	defaultConflictPolicy *conflictPolicy
	// streamQueued counts files queued so far by the running streaming scan.
	streamQueued int
	// hostKeyPrompt holds an unknown SFTP host key while overlayHostKey asks
	// the user whether to trust it, and what target/creds to resume
	// connecting with if they do. Nil the rest of the time.
	hostKeyPrompt *hostKeyPrompt
	// deleteJob is the recursive delete running right now, rendered as a
	// pinned progress row above the bottom pane's tabs. Nil the rest of the
	// time, and only ever one at a time — openDeletePrompt refuses a second.
	deleteJob *deleteJob

	// stats, statsHistory, statsLastBytes, and statsLastSampleAt back the
	// Stats tab (see internal/ui/stats.go). In-memory only, like
	// sessionConflictPolicy. Their lifetime is the connection's: sampling
	// runs from connect to disconnect whether or not the tab is visible, so
	// the graph can show what happened while the user was looking elsewhere.
	stats        statsSnapshot
	statsHistory []int64
	// statsBytes is a short trailing record of the byte counter, used to
	// measure throughput across statsRateWindow rather than between two
	// consecutive ticks — see statsRateWindow for why that matters.
	statsBytes []statsByteSample
	// statsSampling gates the tick chain — see startStatsSampling.
	statsSampling bool
	logs          []string

	theme       tideui.Theme
	themePicker tideui.ThemePicker
	density     tideui.Density
	shadow      bool
	showIcons   bool
	// pillRound draws key pills with rounded Powerline caps instead of square
	// ends; see config.Config.PillEnds.
	pillRound bool
	// omarchySig / omarchyWatching drive the "match-omarchy" theme's
	// live-follow poll (see omarchy_theme.go): omarchySig is the last-seen
	// Omarchy signature, omarchyWatching guards against a second poll loop.
	omarchySig      string
	omarchyWatching bool
	// settingsCursor selects one row in the settings overlay (see
	// settings.go), the same way connectField selects a row in the connect
	// form.
	settingsCursor int
	// settingsDetail is true while the rows pane has focus and false while
	// the sections pane does.
	settingsDetail bool

	fileSplit   tideui.PaneRatio
	bottomSplit tideui.PaneRatio

	// save persists the current settings, if non-nil. It is a seam set by
	// the caller (main) so the UI never touches the filesystem; tests leave
	// it nil and persistence is simply skipped.
	save config.SaveFunc
	// creds remembers a saved profile's password in the OS keyring, if
	// non-nil. Like save, it is a seam: nil means the feature is
	// unavailable, and the connect form's Remember field simply does not
	// appear (see connectFieldVisible).
	creds credstore.Store

	// version is the running binary's version, for the update check to
	// compare against and for Settings to display.
	version string
	// updates is the persisted Updates block, held whole rather than spread
	// across fields. snapshotConfig rebuilds config.Config from the model
	// every time it saves, so a config field with nothing behind it here
	// would be zeroed on the next persist — keeping the block intact is what
	// makes that impossible.
	updates config.Updates
	// updater talks to GitHub. It is a seam, like save and creds: tests
	// swap in one pointed at a stub transport so nothing reaches the
	// network. Never nil — NewModel builds the real one.
	updater *update.Updater
	// update tracks an in-flight or finished update, and is the only thing
	// that raises the topbar notice. It is deliberately not restored from
	// config: the notice is check-first, so a version that was available
	// last run cannot resurface without a live check confirming it.
	update updateProgress
	// restartExec is the freshly installed binary main should exec once the
	// program has exited. Empty means no update was installed this session.
	// The handoff waits for exit rather than spawning from in here so the
	// terminal is restored and two processes never share it.
	restartExec string
	// updateBusyAck records that the "transfers are still running" warning
	// has already been acknowledged for this install attempt.
	updateBusyAck bool

	status    string
	statusErr bool
}

// transferStreamClosed arrives when the engine has shut down and will send no
// more events, so the UI stops waiting on the channel.
type transferStreamClosed struct{}

// defaultParallelTransfers is how many transfers run at once when no config
// value overrides Model.maxParallel.
const defaultParallelTransfers = 2

// maxParallelCap bounds how high +/- can push Model.maxParallel. It exists so
// a runaway keypress cannot start hundreds of concurrent transfers; the pools
// behind ftpsession/sftpsession have their own smaller caps too, but this
// keeps the number sane before it ever reaches them.
const maxParallelCap = 8

// dialTimeout bounds a connect attempt, which can otherwise hang as long as
// the network cares to.
const dialTimeout = 30 * time.Second

// listTimeout bounds a single directory listing. A real server can accept a
// connection and then never answer; without this the pane would sit in its
// loading state forever.
const listTimeout = 20 * time.Second

// firstFileRow is the screen row of the first entry in a file pane:
// topbar (1) + pane top border (1) + pane title header (1) + column
// header (1). Mouse clicks above it are not on an entry.
const firstFileRow = 4

const parentEntryName = ".."

// NewModel builds the UI over a local filesystem and a dialer. It starts
// disconnected; Init dials the first target so the app opens onto something.
//
// cfg supplies the persisted settings. Pass config.Default() or a config.Load
// result — the zero Config would silently turn off shadow and icons, so it is
// not a sensible input. save, when non-nil, is called to persist every change
// the user makes to those settings.
// currentVersion is the running binary's version, as stamped by ldflags. It
// is what an update check compares against, and it is deliberately allowed to
// be empty or "dev": an unreleased build has nothing to update to, and the
// startup check skips entirely rather than making a request whose answer
// could only be discarded (see maybeCheckForUpdatesCmd).
func NewModel(local vfs.FS, dialer session.Dialer, targets []session.Target, cfg config.Config, save config.SaveFunc, creds credstore.Store, currentVersion string) Model {
	cwd, err := os.Getwd()
	if err != nil {
		cwd = "."
	}
	density := tideui.Compact
	if tideui.Density(cfg.Density) == tideui.Comfortable {
		density = tideui.Comfortable
	}
	maxParallel := cfg.MaxParallel
	if maxParallel < 1 {
		maxParallel = defaultParallelTransfers
	}
	model := Model{
		scanFileLimit: cfg.ScanFileLimit,
		scanWorkers:   cfg.ScanWorkers,
		focus:         focusLocal,
		local: filePane{
			title:      "Local",
			path:       cwd,
			selected:   map[string]bool{},
			showHidden: false,
			sortKey:    parseSortKey(cfg.Sort.Key),
			sortDesc:   cfg.Sort.Desc,
		},
		remote: filePane{
			title:      "Remote",
			path:       "",
			selected:   map[string]bool{},
			showHidden: false,
			sortKey:    parseSortKey(cfg.Sort.Key),
			sortDesc:   cfg.Sort.Desc,
		},
		localFS:                     local,
		dialer:                      dialer,
		targets:                     targets,
		profiles:                    profilesFromConfig(cfg.Profiles),
		state:                       connDisconnected,
		nextTransferID:              1,
		maxParallel:                 maxParallel,
		theme:                       themeByName(cfg.Theme),
		density:                     density,
		shadow:                      cfg.Shadow,
		showIcons:                   cfg.ShowIcons,
		pillRound:                   cfg.PillEnds == config.PillEndsRound,
		editorSetting:               cfg.Editor,
		verifyChecksums:             cfg.VerifyChecksums,
		autoReconnect:               cfg.AutoReconnect,
		recoverInterruptedTransfers: cfg.RecoverInterruptedTransfers,
		notifyOnComplete:            cfg.NotifyOnComplete,
		notifier:                    notify.Send,
		checkConnectivity:           cfg.CheckConnectivity,
		defaultConflictPolicy:       parseConflictPolicy(cfg.ConflictPolicy),
		fileSplit:                   tideui.NewPaneRatio(tideui.PaneRatioOptions{Initial: cfg.Layout.FileSplit, Min: 0.25, Max: 0.75, Step: 0.03}),
		bottomSplit:                 tideui.NewPaneRatio(tideui.PaneRatioOptions{Initial: cfg.Layout.BottomSplit, Min: 0.15, Max: 0.50, Step: 0.03}),
		save:                        save,
		creds:                       creds,
		localBookmarks:              append([]string(nil), cfg.LocalBookmarks...),
		bookmarkDeleteIndex:         -1,
		version:                     currentVersion,
		updates:                     cfg.Updates,
		updater:                     update.New(),
		logs:                        []string{"redacted logs enabled"},
		status:                      "ready",
	}
	if model.theme.Name == themeNameMatchOmarchy {
		model.omarchySig = omarchySignatureNow()
		model.omarchyWatching = true
	}
	model.themePicker = tideui.NewThemePicker(tideui.ThemePickerOptions{
		Themes:       appThemes(),
		InitialTheme: model.theme.Name,
		Title:        "THEMES",
	})
	// Listings are asynchronous, and a constructor cannot return commands, so
	// the local pane starts in its loading state and Init issues the request.
	// The remote pane has nothing to list until a connection exists.
	model.local.beginRequest(model.local.path)
	if len(targets) > 0 {
		model.target = targets[0]
		model.state = connConnecting
	}
	return model
}

// EnableTransferLab exposes deterministic fake-transfer scenarios intended
// only for local development. The executable enables it exclusively through
// --transfer-lab, which also selects the demo adapter.
func (m *Model) EnableTransferLab() { m.transferLab = true }

// pillEndsName is the config value for the pill ends setting.
func pillEndsName(round bool) string {
	if round {
		return config.PillEndsRound
	}
	return config.PillEndsSquare
}

// snapshotConfig captures the current settings for persistence.
func (m Model) snapshotConfig() config.Config {
	return config.Config{
		Theme:                       m.theme.Name,
		Density:                     string(m.density),
		Shadow:                      m.shadow,
		ShowIcons:                   m.showIcons,
		PillEnds:                    pillEndsName(m.pillRound),
		MaxParallel:                 m.maxParallel,
		ScanFileLimit:               m.scanFileLimit,
		ScanWorkers:                 m.scanWorkers,
		Editor:                      m.editorSetting,
		VerifyChecksums:             m.verifyChecksums,
		AutoReconnect:               m.autoReconnect,
		RecoverInterruptedTransfers: m.recoverInterruptedTransfers,
		NotifyOnComplete:            m.notifyOnComplete,
		CheckConnectivity:           m.checkConnectivity,
		ConflictPolicy:              m.defaultConflictKey(),
		Layout: config.Layout{
			FileSplit:   m.fileSplit.Value(),
			BottomSplit: m.bottomSplit.Value(),
		},
		Sort: config.Sort{
			Key:  m.sortDefaultPane().sortKey.String(),
			Desc: m.sortDefaultPane().sortDesc,
		},
		Updates:        m.updates,
		LocalBookmarks: append([]string(nil), m.localBookmarks...),
		Profiles:       profilesToConfig(m.profiles),
	}
}

// profilesFromConfig converts persisted profiles into the session.Target shape
// the connect form and dialer use.
func profilesFromConfig(profiles []config.Profile) []session.Target {
	targets := connect.TargetFromProfiles(profiles)
	// A profile from a config that never went through config.Load (a test, a
	// hand-built Config) still needs an identity.
	for i := range targets {
		if targets[i].ID == "" {
			targets[i].ID = config.NewProfileID()
		}
	}
	return targets
}

// profilesToConfig converts saved connection targets into the config schema
// for persistence.
func profilesToConfig(targets []session.Target) []config.Profile {
	if len(targets) == 0 {
		return nil
	}
	profiles := make([]config.Profile, len(targets))
	for i, t := range targets {
		profiles[i] = config.Profile{
			ID:   t.ID,
			Name: t.Name, Protocol: t.Protocol, Host: t.Host,
			Port: t.Port, User: t.User, StartPath: t.StartPath,
			HostKeyPolicy: session.NormalizeHostKeyPolicy(t.HostKeyPolicy),
			Auth:          session.NormalizeAuth(t.Auth),
			IdentityFile:  t.IdentityFile,
			KnownHosts:    t.KnownHosts,
			FTPSCAFile:    t.FTPSCAFile,
			FTPSInsecure:  t.FTPSInsecure,
			LastUsedUnix:  t.LastUsed,
			Bookmarks:     append([]string(nil), t.Bookmarks...),
		}
	}
	return profiles
}

// persist returns a command that saves the current settings, if a saver was
// configured. The save itself runs off the Update goroutine and its failure
// is swallowed on purpose: persistence is best-effort, and a full disk or a
// read-only home directory must never interrupt the UI or stall a keypress
// waiting on disk I/O — config.Save's mkdir, marshal, temp file, and rename
// are exactly the kind of blocking work a tea.Cmd exists to move off Update.
// snapshotConfig runs synchronously here, before the command is returned, so
// the command captures the settings as they were at the moment of the
// change, not whatever they happen to be by the time the command runs.
func (m Model) persist() tea.Cmd {
	if m.save == nil {
		return nil
	}
	save, cfg := m.save, m.snapshotConfig()
	return func() tea.Msg {
		_ = save(cfg)
		return nil
	}
}

func (m Model) Init() tea.Cmd {
	cmds := []tea.Cmd{
		tea.SetWindowTitle("TideFTP"),
		listCmd(m.localFS, paneLocal, m.local.requestToken, m.local.path, m.local.showHidden, listingNavigate),
	}
	// The transfer event pump belongs to a connection, so it starts on connect
	// rather than here.
	if m.state == connConnecting {
		cmds = append(cmds, dialCmd(m.dialer, m.target, session.Credentials{}))
	}
	if m.theme.Name == themeNameMatchOmarchy {
		cmds = append(cmds, omarchyTickCmd())
	}
	if cmd := m.maybeCheckForUpdatesCmd(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	return tea.Batch(cmds...)
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil
	case about.TickMsg:
		// The About animation clock. A tick that outlives the screen (it was
		// closed mid-frame) is dropped, which also ends the loop.
		if m.overlay != overlayAbout {
			return m, nil
		}
		var cmd tea.Cmd
		m.about, cmd = m.about.Update(msg)
		return m, cmd
	case about.CloseMsg:
		if m.overlay == overlayAbout {
			m.overlay = overlayNone
			m.setStatus("")
		}
		return m, nil
	case connectedMsg:
		return m, m.applyConnected(msg)
	case connectFailedMsg:
		return m, m.applyConnectFailed(msg)
	case disconnectedMsg:
		wasAtBottom := m.isAtBottomPane()
		cmd := m.applyDisconnected(msg)
		m.settleBottomOffset(wasAtBottom)
		return m, cmd
	case reconnectTickMsg:
		return m, m.applyReconnectTick(msg)
	case labDropMsg:
		if dropper, ok := m.conn.(interface{ Drop(error) }); ok {
			m.setStatus("transfer lab: injecting connection drop")
			dropper.Drop(errors.New("transfer lab: simulated connection drop"))
		}
		return m, nil
	case listingMsg:
		wasAtBottom := m.isAtBottomPane()
		m.applyListing(msg)
		m.settleBottomOffset(wasAtBottom)
		return m, nil
	case fileActionMsg:
		// A rename refused only because the target name is taken becomes an
		// overwrite confirmation rather than a dead-end error.
		if msg.err != nil && msg.kind == fileActionRename && errors.Is(msg.err, vfs.ErrExists) {
			m.fileAction = &fileActionPrompt{
				kind:    fileActionRenameForce,
				pane:    msg.pane,
				oldName: msg.oldName,
				text:    msg.newName,
			}
			m.overlay = overlayFileAction
			m.setStatus(fmt.Sprintf("%q exists — replace it?", msg.newName))
			return m, nil
		}
		if msg.err != nil {
			m.setError(fmt.Sprintf("%s: %v", fileActionLabel(msg.kind), msg.err))
		} else {
			m.setStatus(fileActionDoneLabel(msg.kind))
		}
		// Refresh even on error: a delete of several items can fail partway
		// through, so the pane may be stale either way. Drop the selection,
		// whose names no longer describe what is on screen.
		if pane := m.filePaneByID(msg.pane); pane != nil {
			pane.selected = map[string]bool{}
		}
		return m, m.requestListing(msg.pane, m.filePaneByID(msg.pane).path, listingRefresh)
	case storedCredentialMsg:
		if msg.token != m.connectCredToken {
			return m, nil // superseded by a later profile selection
		}
		if msg.err != nil {
			m.setError(fmt.Sprintf("load saved password: %v", msg.err))
			return m, nil
		}
		if msg.ok {
			m.connectForm.password = msg.password
			m.connectForm.remember = true
			m.markConnectFieldsFresh(connectFieldPassword)
		}
		return m, nil
	case editPreparedMsg:
		if msg.err != nil {
			m.setError(fmt.Sprintf("edit %s: %v", msg.name, msg.err))
			return m, nil
		}
		editor, err := editorCommand(m.editorSetting, msg.tmpPath)
		if err != nil {
			os.Remove(msg.tmpPath)
			m.setError(err.Error())
			return m, nil
		}
		m.pendingEdit = &pendingEdit{pane: msg.pane, path: msg.path, name: msg.name, tmpPath: msg.tmpPath, sum: msg.sum}
		m.setStatus("editing " + msg.name)
		return m, tea.ExecProcess(editor, func(err error) tea.Msg {
			return editorClosedMsg{err: err}
		})
	case editorClosedMsg:
		edit := m.pendingEdit
		m.pendingEdit = nil
		if edit == nil {
			return m, nil
		}
		if msg.err != nil {
			os.Remove(edit.tmpPath)
			m.setError(fmt.Sprintf("editor: %v", msg.err))
			return m, nil
		}
		// The connection can drop while the editor is open — it is the one
		// place the user spends minutes away from the app. Writing back
		// through a filesystem that no longer exists would panic on a nil
		// interface, so the edit is kept on disk and the user told where,
		// rather than removed along with their work.
		saveFS := m.fsByID(edit.pane)
		if saveFS == nil {
			m.setError(fmt.Sprintf("connection lost while editing %s — your changes are kept at %s", edit.name, edit.tmpPath))
			return m, nil
		}
		return m, editSaveCmd(saveFS, *edit)
	case editSavedMsg:
		if msg.err != nil {
			m.setError(fmt.Sprintf("save %s: %v", msg.name, msg.err))
			return m, nil
		}
		if !msg.changed {
			m.setStatus(msg.name + " unchanged")
			return m, nil
		}
		m.setStatus("saved " + msg.name)
		return m, m.requestListing(msg.pane, m.filePaneByID(msg.pane).path, listingRefresh)
	case clipboardCopiedMsg:
		m.applyClipboardCopied(msg)
		return m, nil
	case imageOpenedMsg:
		if msg.tempPath != "" {
			m.imageTempPaths = append(m.imageTempPaths, msg.tempPath)
		}
		m.setStatus("opened " + msg.name + " in the default image viewer")
		return m, nil
	case previewLoadedMsg:
		if msg.err != nil {
			m.setError(fmt.Sprintf("preview %s: %v", msg.name, msg.err))
			return m, nil
		}
		m.openPreview(msg)
		return m, nil
	case serverConnectMsg:
		if msg.found {
			m.overlay = overlayNone
			return m, m.connect(msg.target, session.Credentials{
				Password:     msg.password,
				PasswordOnly: msg.target.Protocol == session.ProtocolSFTP,
			})
		}
		cmd := m.openConnectFormFromList(msg.target, connectFieldPassword)
		m.setStatus("enter password for " + msg.target.Label())
		return m, cmd
	case connTestMsg:
		m.applyConnTest(msg)
		return m, nil
	case sshImportMsg:
		m.applySSHImport(msg)
		return m, nil
	case credentialSyncMsg:
		// Success says nothing new: the "saved profile"/"deleted profile"
		// status set synchronously already covers it, and this must not
		// clobber that with a redundant message. A failure does need
		// reporting — the user otherwise has no way to know a password they
		// asked to be remembered was not.
		if msg.err != nil {
			m.setError(fmt.Sprintf("password not saved: %v", msg.err))
		}
		return m, nil
	case preflightScanMsg:
		if !m.acceptsScan(msg.token) {
			return m, nil
		}
		m.finishScan()
		m.scanEvents = nil
		if m.overlay == overlayScanning {
			m.overlay = overlayNone
		}
		wasAtBottom := m.isAtBottomPane()
		m.applyPreflightScan(msg)
		m.settleBottomOffset(wasAtBottom)
		return m, nil
	case preflightBatchMsg:
		if !m.acceptsScan(msg.token) {
			return m, nil
		}
		if policy := m.effectiveConflictPolicy(); policy != nil {
			msg.scan.resolveAllRemaining(*policy)
		}
		// Downloads are underway; the scan carries on in the background.
		if m.overlay == overlayScanning {
			m.overlay = overlayNone
		}
		wasAtBottom := m.isAtBottomPane()
		m.streamQueued += m.commitScan(msg.scan)
		m.setStatus(fmt.Sprintf("scanning… queued %d so far", m.streamQueued))
		m.settleBottomOffset(wasAtBottom)
		if m.scanEvents != nil {
			return m, waitForScanEvent(m.scanEvents)
		}
		return m, nil
	case recoveryScanMsg:
		if !m.acceptsScan(msg.token) {
			return m, nil
		}
		m.finishScan()
		m.scanEvents = nil
		if m.overlay == overlayScanning {
			m.overlay = overlayNone
		}
		m.applyInterruptedRecovery(msg)
		return m, nil
	case syncScanMsg:
		m.applySyncScan(msg)
		return m, nil
	case syncPruneMsg:
		if msg.err != nil {
			m.setError(fmt.Sprintf("prune: removed %d, %d failed (%v)", msg.removed, msg.failed, msg.err))
		} else if msg.removed > 0 {
			m.setStatus(fmt.Sprintf("pruned %d extra item(s)", msg.removed))
		}
		return m, m.refresh()
	case transfer.Event:
		// Applying an event can finish a transfer, which frees a slot for the
		// next queued one, which is why startQueuedTransfers runs here too.
		wasAtBottom := m.isAtBottomPane()
		verify := m.applyTransferEvent(msg)
		// Enough failures back to back earns one connectivity probe. It runs
		// alongside the event pump; while it is in flight startQueuedTransfers
		// holds the queue, so a dead link is not fed the whole batch.
		connectivity := m.noteTransferOutcome(msg)
		if msg.Terminal() && m.notifyOnComplete {
			m.notifyPending = true
		}
		notified := m.queueNotification()
		m.startQueuedTransfers()
		m.settleBottomOffset(wasAtBottom)
		// When a terminal event empties the queue, re-list the panes so the
		// files a batch just moved actually appear at their destination
		// without the user navigating away and back. Only on drain, so a big
		// mirror lists once at the end rather than after every file.
		var settle tea.Cmd
		if msg.Terminal() && !m.queueBusy() {
			settle = m.relistPanes()
		}
		if !m.connected() {
			return m, tea.Batch(verify, settle, connectivity, notified)
		}
		return m, tea.Batch(verify, settle, connectivity, notified, waitForTransferEvent(m.engine.Events()))
	case connectivityResultMsg:
		return m, m.applyConnectivityResult(msg)
	case connectivityRetryMsg:
		return m, m.applyConnectivityRetry(msg)
	case verifyDoneMsg:
		wasAtBottom := m.isAtBottomPane()
		m.applyVerifyDone(msg)
		m.settleBottomOffset(wasAtBottom)
		return m, m.queueNotification()
	case notifyDoneMsg:
		m.applyNotifyDone(msg)
		return m, nil
	case transferStreamClosed:
		return m, nil
	case deleteScanMsg:
		if !m.acceptsScan(msg.token) {
			return m, nil
		}
		m.finishScan()
		m.scanEvents = nil
		if m.overlay == overlayScanning {
			m.overlay = overlayNone
		}
		m.applyDeleteScan(msg)
		return m, nil
	case scanProgressMsg:
		if !m.acceptsScan(msg.token) {
			return m, nil
		}
		m.applyScanProgress(msg)
		if m.scanEvents != nil {
			return m, waitForScanEvent(m.scanEvents)
		}
		return m, nil
	case scanStreamClosed:
		return m, nil
	case scanTickMsg:
		return m, m.advanceScan()
	case deleteEvent:
		// Each batch can add a pile of lines to the Log tab, so the same
		// auto-follow the transfer tabs get applies here.
		wasAtBottom := m.isAtBottomPane()
		cmd := m.applyDeleteEvent(msg)
		m.settleBottomOffset(wasAtBottom)
		return m, cmd
	case deleteStreamClosed:
		wasAtBottom := m.isAtBottomPane()
		cmd := m.applyDeleteDone()
		m.settleBottomOffset(wasAtBottom)
		m.clampBottomCursor()
		return m, cmd
	case deleteTickMsg:
		return m, m.applyDeleteTick()
	case updateCheckedMsg:
		return m, m.applyUpdateChecked(msg)
	case updateDownloadedMsg:
		return m, m.applyUpdateDownloaded(msg)
	case updateInstalledMsg:
		return m, m.applyUpdateInstalled(msg)
	case updateTickMsg:
		return m, m.applyUpdateTick()
	case statsTickMsg:
		return m, m.applyStatsTick()
	case omarchyTickMsg:
		return m, m.applyOmarchyTick()
	case tea.MouseMsg:
		return m.updateMouse(msg)
	case tea.KeyMsg:
		return m.updateKey(msg)
	}
	return m, nil
}

// updateKey handles a key press. Actions taken here (queuing a transfer,
// logging a connect attempt, a transfer advancing) can grow or shrink the
// row count for whichever bottom-pane tab is active; the deferred settle
// call keeps the view pinned to the bottom if it was already there
// (auto-follow), on every return path, without needing it duplicated at
// each early return. Two escape hatches opt out of the follow snap: tabSwitch
// (setBottomTab already picks the right offset for a freshly opened tab) and
// manualScroll (the user is deliberately scrolling the bottom pane, so their
// input must not be overridden by auto-follow — it's still clamped though).
func (m Model) updateKey(msg tea.KeyMsg) (result tea.Model, cmd tea.Cmd) {
	wasAtBottom := m.isAtBottomPane()
	tabSwitch := false
	manualScroll := false
	defer func() {
		next, ok := result.(Model)
		if !ok || tabSwitch {
			return
		}
		if manualScroll {
			next.clampBottomOffset()
		} else {
			next.settleBottomOffset(wasAtBottom)
		}
		result = next
	}()

	// ctrl+c is the reflex for "get me out of here" and has to work from
	// inside every overlay, not only from the panes underneath them — an
	// overlay that swallows it reads as a hung app. It is handled ahead of
	// the overlay dispatch for exactly that reason. From the quit
	// confirmation itself it is the hard exit, so a user who means it is
	// never asked twice.
	if msg.String() == "ctrl+c" {
		if m.overlay == overlayQuitConfirm {
			return m, m.quitNow()
		}
		m.overlay = overlayNone
		return m, m.requestQuit()
	}

	if m.overlay == overlayTheme {
		action := m.themePicker.Update(msg)
		m.theme = m.themePicker.PreviewTheme()
		switch action {
		case tideui.ThemePickerConfirm:
			m.overlay = overlayNone
			m.theme = m.themePicker.ConfirmedTheme()
			m.setStatus("theme set to " + m.theme.Name)
			if m.theme.Name == themeNameMatchOmarchy {
				if t, ok := resolveOmarchyTheme(); ok {
					m.theme = t
				}
				return m, tea.Batch(m.persist(), m.startOmarchyWatch())
			}
			m.omarchyWatching = false
			return m, m.persist()
		case tideui.ThemePickerCancel:
			m.overlay = overlayNone
			m.theme = m.themePicker.ConfirmedTheme()
			m.setStatus("theme unchanged")
		}
		return m, nil
	}
	if m.overlay == overlayConnect {
		return m, m.handleConnectKey(msg)
	}
	if m.overlay == overlaySettings {
		return m, m.handleSettingsKey(msg)
	}
	if m.overlay == overlayCommandPalette {
		return m, m.handleCommandPaletteKey(msg)
	}
	if m.overlay == overlayTransferLab {
		return m, m.handleTransferLabKey(msg)
	}
	if m.overlay == overlayFileAction {
		return m, m.handleFileActionKey(msg)
	}
	if m.overlay == overlayConnections {
		return m, m.handleConnectionsKey(msg)
	}
	if m.overlay == overlayBookmarks {
		return m, m.handleBookmarksKey(msg)
	}
	if m.overlay == overlayHelp {
		return m, m.handleHelpKey(msg)
	}
	if m.overlay == overlayAbout {
		return m, m.handleAboutKey(msg)
	}
	if m.overlay == overlayChangelog {
		return m, m.handleChangelogKey(msg)
	}
	if m.overlay == overlayPreview {
		return m, m.handlePreviewKey(msg)
	}
	if m.overlay == overlayScanning {
		if msg.String() == "esc" || msg.String() == "q" {
			m.cancelScan()
		}
		return m, nil
	}
	if m.overlay == overlayRecovery {
		return m, m.handleRecoveryKey(msg)
	}
	if m.overlay == overlayConflict {
		return m, m.handleConflictKey(msg)
	}
	if m.overlay == overlaySync {
		return m, m.handleSyncKey(msg)
	}
	if m.overlay == overlayUpdate {
		return m, m.handleUpdateKey(msg)
	}
	if m.overlay != overlayNone {
		switch msg.String() {
		case "esc", "q", "n":
			if m.overlay == overlayPreflight {
				m.preflight = nil
			}
			if m.overlay == overlayHostKey {
				m.hostKeyPrompt = nil
			}
			m.overlay = overlayNone
			m.setStatus("cancelled")
		case "enter", "y":
			switch m.overlay {
			case overlayPreflight:
				m.overlay = overlayNone
				return m, m.confirmPreflightQueue()
			case overlayHelp:
				m.overlay = overlayNone
			case overlayHostKey:
				m.overlay = overlayNone
				return m, m.trustHostKey(false)
			case overlayQuitConfirm:
				return m, m.quitNow()
			}
		case "r":
			if m.overlay == overlayHostKey {
				m.overlay = overlayNone
				return m, m.trustHostKey(true)
			}
		}
		return m, nil
	}

	// ctrl+k is a control chord, not filter text, so it stays global even
	// while a filter input is open. handleFilterKey would otherwise drop it
	// silently, and the command palette is the one reliable way out of a
	// key-capturing input.
	if msg.String() == "ctrl+k" {
		m.openCommandPalette()
		return m, nil
	}

	// A pane with its filter input open is a live text field: keystrokes edit
	// the query rather than triggering the single-letter bindings below.
	if fp := m.focusedFilePane(); fp != nil && fp.filtering {
		cmd := m.handleFilterKey(msg)
		m.clampCursors()
		return m, cmd
	}

	switch msg.String() {
	case "q":
		return m, m.requestQuit()
	case "/":
		if fp := m.focusedFilePane(); fp != nil {
			fp.filtering = true
			m.setStatus("filter: type to narrow · enter accepts · esc clears")
		} else {
			m.setStatus("filter: focus a file pane first")
		}
	case "s":
		m.cycleSortKey()
		cmd = m.persist()
	case "S":
		m.toggleSortDir()
		cmd = m.persist()
	case "tab", "shift+tab":
		m.toggleFilePaneFocus()
	case "up", "k":
		manualScroll = m.focus == focusQueue
		m.moveCursor(-1)
	case "down", "j":
		manualScroll = m.focus == focusQueue
		m.moveCursor(1)
	case "pgup":
		manualScroll = m.focus == focusQueue
		m.moveCursor(-m.pageRows())
	case "pgdown":
		manualScroll = m.focus == focusQueue
		m.moveCursor(m.pageRows())
	case "ctrl+u":
		manualScroll = m.focus == focusQueue
		m.moveCursor(-max(1, m.pageRows()/2))
	case "ctrl+d":
		manualScroll = m.focus == focusQueue
		m.moveCursor(max(1, m.pageRows()/2))
	case "home", "g":
		manualScroll = m.focus == focusQueue
		m.jumpCursor(false)
	case "end", "G":
		manualScroll = m.focus == focusQueue
		m.jumpCursor(true)
	case "enter":
		cmd = m.activateCursor()
	case "backspace":
		cmd = m.parentDir()
	case "left", "h":
		m.focus = focusLocal
	case "right", "l":
		m.focusRemotePane()
	case "n":
		m.openMkdirPrompt()
	case "f2":
		m.openRenamePrompt()
	case "m":
		m.openChmodPrompt()
	case "delete":
		cmd = m.openDeletePrompt()
	case " ":
		m.toggleSelection()
	case "esc":
		if fp := m.focusedFilePane(); fp != nil && fp.filterActive() {
			fp.clearFilter(m.filePaneVisibleRows())
			m.setStatus("filter cleared")
		} else {
			m.clearSelection()
		}
	case "ctrl+a":
		m.selectAll()
	case ".":
		cmd = m.toggleHidden()
	case "i":
		m.showIcons = !m.showIcons
		if m.showIcons {
			m.setStatus("icons on")
		} else {
			m.setStatus("icons off")
		}
		cmd = m.persist()
	case "u":
		cmd = m.queueUpload()
	case "d":
		cmd = m.queueDownload()
	case "M":
		cmd = m.startSync()
	case "e":
		cmd = m.startEdit()
	case "v":
		cmd = m.startPreview()
	case "y":
		cmd = m.copySelectedPaths()
	case "x":
		// A running delete is the more urgent thing to be able to stop, and it
		// has no queue row of its own to aim at.
		if !m.cancelDeleteJob() {
			m.cancelActiveTransfers()
		}
	case "R":
		cmd = m.retrySelectedTransfer()
	case "+":
		cmd = m.adjustMaxParallel(1)
	case "-":
		cmd = m.adjustMaxParallel(-1)
	case "r":
		cmd = m.refresh()
	case "c":
		cmd = m.openConnections()
	case "b":
		cmd = m.openBookmarks()
	case "B":
		cmd = m.toggleBookmark()
	case "U":
		m.openUpdateOverlay()
	case "t":
		m.overlay = overlayTheme
		m.themePicker.Open(m.theme.Name)
	case ",":
		m.openSettings()
	case "?":
		m.openHelpOverlay()
	case "A":
		cmd = m.openAbout()
	case "shift+left":
		m.fileSplit.Shrink()
		m.setStatus("local pane narrower")
		cmd = m.persist()
	case "shift+right":
		m.fileSplit.Grow()
		m.setStatus("local pane wider")
		cmd = m.persist()
	case "shift+up":
		m.bottomSplit.Grow()
		m.setStatus("transfer pane taller")
		cmd = m.persist()
	case "shift+down":
		m.bottomSplit.Shrink()
		m.setStatus("transfer pane shorter")
		cmd = m.persist()
	case "ctrl+0":
		m.fileSplit = tideui.NewPaneRatio(tideui.PaneRatioOptions{Initial: 0.5, Min: 0.25, Max: 0.75, Step: 0.03})
		m.bottomSplit = tideui.NewPaneRatio(tideui.PaneRatioOptions{Initial: 0.28, Min: 0.15, Max: 0.50, Step: 0.03})
		m.setStatus("layout reset")
		cmd = m.persist()
	case "1":
		tabSwitch = true
		m.focus = focusQueue
		m.setBottomTab(tabQueue)
	case "2":
		tabSwitch = true
		m.focus = focusQueue
		m.setBottomTab(tabFailed)
	case "3":
		tabSwitch = true
		m.focus = focusQueue
		m.setBottomTab(tabHistory)
	case "4":
		tabSwitch = true
		m.focus = focusQueue
		m.setBottomTab(tabLog)
	case "5":
		tabSwitch = true
		m.focus = focusQueue
		m.setBottomTab(tabStats)
	}
	m.clampCursors()
	return m, cmd
}

func (m Model) updateMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	// Wheel ticks arrive as presses of a wheel "button"; only the left
	// button clicks or drags. Right and middle clicks do nothing.
	scroll := 0
	switch {
	case msg.Button == tea.MouseButtonWheelUp && msg.Action == tea.MouseActionPress:
		scroll = -wheelScrollRows
	case msg.Button == tea.MouseButtonWheelDown && msg.Action == tea.MouseActionPress:
		scroll = wheelScrollRows
	case msg.Button == tea.MouseButtonLeft && (msg.Action == tea.MouseActionPress || msg.Action == tea.MouseActionMotion):
	default:
		return m, nil
	}
	// topPaneHeight is what View actually draws with, so the hit test and
	// the drawn boundary agree even when the layout clamp bites.
	topHeight := m.topPaneHeight()
	bottomStart := 1 + topHeight
	localWidth := max(20, int(float64(m.width)*m.fileSplit.Value()))
	visible := m.filePaneVisibleRows()
	switch {
	case msg.Y < bottomStart && msg.X < localWidth:
		m.focus = focusLocal
		if scroll != 0 {
			m.local.scrollBy(scroll, visible)
		} else {
			m.cursorFromMouse(&m.local, msg.Y)
		}
	case msg.Y < bottomStart:
		if m.focusRemotePane() {
			if scroll != 0 {
				m.remote.scrollBy(scroll, visible)
			} else {
				m.cursorFromMouse(&m.remote, msg.Y)
			}
		}
	default:
		m.focus = focusQueue
		if scroll != 0 {
			m.scrollBottom(scroll)
		}
	}
	return m, nil
}

// hostKeyPrompt holds an unknown SFTP host key while overlayHostKey asks the
// user whether to trust it, and what target/creds to resume connecting with
// if they do.
type hostKeyPrompt struct {
	target session.Target
	creds  session.Credentials // creds used for the attempt that hit this
	err    *session.UntrustedHostKeyError
}

// trustHostKey resumes the connect attempt m.hostKeyPrompt is waiting on,
// telling the Dialer to accept the exact key it already showed the user.
// remember additionally persists it to known_hosts so future attempts never
// ask again for this host.
func (m *Model) trustHostKey(remember bool) tea.Cmd {
	prompt := m.hostKeyPrompt
	m.hostKeyPrompt = nil
	if prompt == nil {
		return nil
	}
	creds := prompt.creds
	creds.TrustedHostKey = prompt.err.Key
	creds.RememberHostKey = remember
	return m.connect(prompt.target, creds)
}

// connect starts dialing target as creds at the user's request, tearing down
// any existing connection first. Asking for a connection by hand also calls
// off any auto-reconnect campaign still running: the user has said where
// they want to be, and a backoff timer set before they said it must not
// drag them somewhere else.
func (m *Model) connect(target session.Target, creds session.Credentials) tea.Cmd {
	m.cancelReconnect()
	return m.connectFor(target, creds)
}

// connectFor is the dial itself, shared by the user-driven connect above and
// by an auto-reconnect redial, which must not cancel the campaign it is
// part of.
func (m *Model) connectFor(target session.Target, creds session.Credentials) tea.Cmd {
	if target.Protocol == session.ProtocolSFTP {
		if creds.IdentityFile == "" {
			creds.IdentityFile = target.IdentityFile
		}
		if creds.KnownHostsPath == "" {
			creds.KnownHostsPath = target.KnownHosts
		}
	}
	if session.IsFTPS(target.Protocol) {
		if creds.FTPSCAFile == "" {
			creds.FTPSCAFile = target.FTPSCAFile
		}
		creds.FTPSInsecure = creds.FTPSInsecure || target.FTPSInsecure
	}
	cmds := []tea.Cmd{}
	if m.conn != nil {
		cmds = append(cmds, closeConnCmd(m.conn))
		m.clearConnection("reconnecting", false)
	}
	m.target = target
	m.lastCreds = creds
	m.state = connConnecting
	m.connErr = nil
	m.setStatus("connecting to " + target.Label())
	m.appendLog("connect " + target.Address() + " as " + target.User + " (credentials redacted)")
	return tea.Batch(append(cmds, dialCmd(m.dialer, target, creds))...)
}

// disconnect ends the current connection at the user's request.
func (m *Model) disconnect() tea.Cmd {
	if m.conn == nil {
		m.setError("not connected")
		return nil
	}
	conn := m.conn
	m.cancelReconnect()
	m.setStatus("disconnecting from " + m.target.Label())
	return closeConnCmd(conn)
}

func dialCmd(dialer session.Dialer, target session.Target, creds session.Credentials) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
		defer cancel()
		conn, err := dialer.Dial(ctx, target, creds)
		if err != nil {
			return connectFailedMsg{target: target, creds: creds, err: err}
		}
		return connectedMsg{target: target, conn: conn}
	}
}

// watchConnCmd parks on the connection's Done channel and reports the end,
// whether that was a Close we asked for or the server going away.
func watchConnCmd(conn session.Conn) tea.Cmd {
	return func() tea.Msg {
		err := <-conn.Done()
		return disconnectedMsg{conn: conn, err: err}
	}
}

func closeConnCmd(conn session.Conn) tea.Cmd {
	return func() tea.Msg {
		_ = conn.Close()
		return nil
	}
}

// applyConnected wires a live connection into the UI: its filesystem, its
// transfer engine, the event pump, the drop watcher, and the first listing.
func (m *Model) applyConnected(msg connectedMsg) tea.Cmd {
	// A connection that arrives after the user moved on is closed, not used.
	if m.state != connConnecting || !msg.target.SameConnection(m.target) {
		return closeConnCmd(msg.conn)
	}
	m.conn = msg.conn
	m.remoteFS = msg.conn.FS()
	m.engine = msg.conn.Engine()
	m.state = connConnected
	m.connErr = nil
	m.setStatus("connected to " + msg.target.Label())
	m.appendLog("connected " + msg.target.Address())

	m.remote.reset()
	m.remote.path = ""
	// A reconnect returns the user to the directory they were in when the
	// connection dropped; a fresh connect opens the target's home.
	openPath := msg.target.Home()
	if resume, ok := m.reconnectResumePath(); ok {
		openPath = resume
		m.setStatus("reconnected to " + msg.target.Label())
	}
	cmds := []tea.Cmd{
		waitForTransferEvent(msg.conn.Engine().Events()),
		watchConnCmd(msg.conn),
		// Sampling starts with the connection, not with the Stats tab, so
		// the graph covers everything this connection did.
		m.startStatsSampling(),
		m.requestListing(paneRemote, openPath, listingNavigate),
	}
	if used := m.markProfileUsed(msg.target.ID); used != nil {
		cmds = append(cmds, used)
	}
	if recovery := m.startInterruptedRecovery(); recovery != nil {
		cmds = append(cmds, recovery)
	}
	return tea.Batch(cmds...)
}

// applyConnectFailed records a connect attempt that never opened, and
// returns the command that waits out the next backoff when the attempt was
// part of an auto-reconnect campaign. An unknown host key ends any campaign:
// it needs an answer from the user, and redialling behind a prompt they have
// not answered would just raise it again.
func (m *Model) applyConnectFailed(msg connectFailedMsg) tea.Cmd {
	if m.state != connConnecting || !msg.target.SameConnection(m.target) {
		return nil
	}
	m.state = connFailed
	m.connErr = msg.err
	var hostKeyErr *session.UntrustedHostKeyError
	if errors.As(msg.err, &hostKeyErr) {
		m.cancelReconnect()
		m.hostKeyPrompt = &hostKeyPrompt{target: msg.target, creds: msg.creds, err: hostKeyErr}
		m.overlay = overlayHostKey
		m.setStatus("unknown host key for " + msg.target.Address())
		return nil
	}
	m.setError(fmt.Sprintf("connect %s: %v", msg.target.Label(), msg.err))
	return m.reconnectAfterFailure()
}

// applyDisconnected tears the connection down. Anything in flight is marked
// failed: the bytes stopped moving whether or not the user asked them to.
func (m *Model) applyDisconnected(msg disconnectedMsg) tea.Cmd {
	if msg.conn != m.conn {
		// A previous connection finishing after we moved on. Whatever it was
		// carrying was already failed when we moved on — see connect.
		return nil
	}
	reason := "disconnected"
	if msg.err != nil {
		reason = msg.err.Error()
	}
	// Captured before clearConnection, which drops the remote pane's path,
	// so an auto-reconnect can put the user back where they were.
	resumePath := m.remote.path
	m.clearConnection(reason, msg.err != nil && m.autoReconnect && m.recoverInterruptedTransfers)
	m.appendLog("connection ended: " + reason)
	if msg.err == nil {
		m.state = connDisconnected
		m.setStatus("disconnected")
		return nil
	}
	m.state = connFailed
	m.connErr = msg.err
	// An auto-reconnect campaign reports the drop in its own status line,
	// together with when it will try again, so it does not need this one
	// repeated ahead of it.
	if cmd := m.beginReconnect(resumePath); cmd != nil {
		return cmd
	}
	m.setError("connection lost: " + msg.err.Error())
	return nil
}

// clearConnection drops every reference to the live connection, so a stale
// adapter can never be used after the connection has ended, and fails any
// transfer that was still relying on it — Queued or Active — with reason.
//
// It has to do the failing itself rather than leaving it to the disconnect
// message that will eventually arrive: connect calls this synchronously to
// tear down the previous connection before dialing the next one, and by the
// time that old connection's own disconnectedMsg lands, m.conn already names
// the new connection, so applyDisconnected's staleness check would discard
// it — and the transfers it was carrying would stay Active forever.
func (m *Model) clearConnection(reason string, retryOnReconnect bool) {
	for i := range m.transfers {
		if m.transfers[i].Status == domain.Queued || m.transfers[i].Status == domain.Active {
			m.transfers[i].Status = domain.Failed
			m.transfers[i].FinishedAt = time.Now()
			m.transfers[i].RetryOnReconnect = retryOnReconnect
			if retryOnReconnect {
				m.transfers[i].Message = "interrupted — waiting to reconnect"
			} else {
				m.transfers[i].Message = reason
			}
		}
	}
	// A delete walking the remote tree cannot continue without the adapter it
	// was given. It is cancelled rather than cleared: its event stream still
	// has to drain before applyDeleteDone can report how far it got.
	if m.deleteJob != nil && m.deleteJob.pane == paneRemote {
		m.deleteJob.canceled = true
		m.deleteJob.cancel()
	}
	m.conn = nil
	m.remoteFS = nil
	m.engine = nil
	m.state = connDisconnected
	// The graph belongs to the connection that produced it.
	m.stopStatsSampling()
	m.remote.entries = nil
	m.remote.path = ""
	m.remote.loading = false
	m.remote.pendingPath = ""
	m.remote.reset()
	// A live filter input must not survive a drop: the reconnect can take
	// seconds, and leaving a pane in key-capturing mode would swallow every
	// command the user tried after the connection came back. The applied
	// query stays; only the input closes.
	m.local.filtering = false
	m.remote.filtering = false
	// The connectivity pause belongs to the connection that dropped. The
	// reconnect/recovery flow owns the link from here.
	m.resetConnectivity()
	if m.focus == focusRemote {
		m.focus = focusLocal
	}
}

// connected reports whether the remote pane and the transfer queue can do
// anything at all.
func (m Model) connected() bool {
	return m.state == connConnected && m.conn != nil && m.remoteFS != nil && m.engine != nil
}

// refresh re-reads both panes in place, keeping cursors and selections.
func (m *Model) refresh() tea.Cmd {
	m.setStatus("refreshing")
	return m.relistPanes()
}

// relistPanes re-reads both panes in place without touching the status line,
// for the automatic refresh after a transfer batch finishes — see the
// transfer.Event handler. A completed upload's new files, or a completed
// download's, only show up once the destination directory is listed again;
// doing it here saves the user the manual "leave the directory and come
// back" they would otherwise need.
func (m *Model) relistPanes() tea.Cmd {
	cmds := []tea.Cmd{m.requestListing(paneLocal, m.local.path, listingRefresh)}
	if m.connected() {
		cmds = append(cmds, m.requestListing(paneRemote, m.remote.path, listingRefresh))
	}
	return tea.Batch(cmds...)
}

// queueBusy reports whether any transfer is still queued or running.
func (m Model) queueBusy() bool {
	for _, t := range m.transfers {
		if t.Status == domain.Queued || t.Status == domain.Active {
			return true
		}
	}
	return false
}

// requestListing issues a List for dirPath and returns the command that runs
// it off the UI goroutine. The pane keeps its current contents until the reply
// arrives, so a listing that fails or never answers leaves the pane usable.
func (m *Model) requestListing(pane paneID, dirPath string, kind listingKind) tea.Cmd {
	if pane == paneRemote && m.remoteFS == nil {
		m.setError("not connected")
		return nil
	}
	target := m.filePaneByID(pane)
	token := target.beginRequest(dirPath)
	return listCmd(m.fsByID(pane), pane, token, dirPath, target.showHidden, kind)
}

// listCmd is a free function rather than a method because Init has a value
// receiver and cannot record the request on the model; NewModel does that part.
func listCmd(fs vfs.FS, pane paneID, token int, dirPath string, showHidden bool, kind listingKind) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), listTimeout)
		defer cancel()
		entries, err := fs.List(ctx, dirPath, showHidden)
		return listingMsg{pane: pane, token: token, kind: kind, path: dirPath, entries: entries, err: err}
	}
}

// applyListing folds one reply into its pane, ignoring stale replies and
// leaving the pane untouched when the listing failed.
func (m *Model) applyListing(msg listingMsg) {
	target := m.filePaneByID(msg.pane)
	if msg.token != target.requestToken {
		return
	}
	target.loading = false
	target.pendingPath = ""
	if msg.err != nil {
		m.setError(fmt.Sprintf("%s: %v", msg.pane, msg.err))
		return
	}
	target.entries = msg.entries
	switch msg.kind {
	case listingNavigate:
		target.path = msg.path
		target.reset()
	case listingRefresh:
		target.clamp(m.filePaneVisibleRows())
	}
	if msg.pane == paneLocal {
		m.prependPaneParent(&m.local, m.localFS, msg.kind)
		target.clamp(m.filePaneVisibleRows())
	}
	if msg.pane == paneRemote && m.remoteFS != nil {
		m.prependPaneParent(&m.remote, m.remoteFS, msg.kind)
		target.clamp(m.filePaneVisibleRows())
	}
	if msg.pane == paneIdentity {
		m.prependPaneParent(&m.connectIdentityPane, m.localFS, msg.kind)
		target.clamp(connectIdentityBrowserHeight - 1)
	}
	// The pane filter belongs to one directory: walking into a new one drops
	// it, re-reading the same one (a refresh, a hidden-files toggle) keeps it
	// and reapplies it to the fresh listing. The identity browser has no
	// filter of its own.
	if msg.pane != paneIdentity {
		if msg.kind == listingNavigate {
			target.filter, target.filtering = "", false
		}
		target.allEntries = target.entries
		sortEntries(target.allEntries, target.sortKey, target.sortDesc)
		target.applyFilter(m.filePaneVisibleRows())
	}
	// Deliberately not clearing an error status here: refresh lists both
	// panes, so a success on one would wipe a genuine failure reported by the
	// other. The next action replaces the status anyway.
}

func parentDirEntry() domain.Entry {
	return domain.Entry{Name: parentEntryName, Kind: domain.EntryDir, Mode: "drwxr-xr-x"}
}

func isParentDirEntry(entry domain.Entry) bool {
	return entry.Name == parentEntryName && entry.IsDir()
}

func (m *Model) prependPaneParent(pane *filePane, fs vfs.FS, kind listingKind) {
	if pane.path == "" || fs.Parent(pane.path) == pane.path {
		return
	}
	if len(pane.entries) > 0 && isParentDirEntry(pane.entries[0]) {
		return
	}
	pane.entries = append([]domain.Entry{parentDirEntry()}, pane.entries...)
	// A fresh directory starts on its first real row rather than on "..";
	// a refresh already holds a cursor that counted the ".." row.
	if kind == listingNavigate {
		pane.cursor++
	}
}

// navigateTo walks a pane to dirPath. The path is not committed until the
// listing succeeds, so a directory that cannot be read leaves the pane where
// it was.
func (m *Model) navigateTo(pane paneID, dirPath string) tea.Cmd {
	return m.requestListing(pane, dirPath, listingNavigate)
}

func (m *Model) filePaneByID(pane paneID) *filePane {
	if pane == paneLocal {
		return &m.local
	}
	if pane == paneIdentity {
		return &m.connectIdentityPane
	}
	return &m.remote
}

func (m Model) fsByID(pane paneID) vfs.FS {
	if pane == paneLocal || pane == paneIdentity {
		return m.localFS
	}
	return m.remoteFS
}

// focusedPaneID reports which file pane has focus, and whether one does at all
// (the transfers pane is not a file pane).
func (m Model) focusedPaneID() (paneID, bool) {
	switch m.focus {
	case focusLocal:
		return paneLocal, true
	case focusRemote:
		return paneRemote, true
	default:
		return paneLocal, false
	}
}

func (m *Model) moveCursor(delta int) {
	switch m.focus {
	case focusLocal:
		m.local.cursor += delta
	case focusRemote:
		m.remote.cursor += delta
	case focusQueue:
		switch m.bottomTab {
		case tabLog:
			// The log has lines to scroll through, not rows to select.
			m.bottomOffset = max(0, m.bottomOffset+delta)
		case tabStats:
			// A fixed live view of recent history, not a document — nothing
			// to scroll or select.
		default:
			m.bottomCursor += delta
		}
	}
}

// activateCursor opens the directory under the cursor in the focused pane.
func (m *Model) activateCursor() tea.Cmd {
	pane, ok := m.focusedPaneID()
	if !ok {
		return nil
	}
	target := m.filePaneByID(pane)
	entry, found := target.current()
	// IsDirLike, not IsDir: a symlink pointing at a directory is one to open,
	// and refusing silently — which is what requiring a real directory did —
	// makes enter look broken on exactly the layouts this app is for.
	if !found || !entry.IsDirLike() {
		return nil
	}
	if isParentDirEntry(entry) {
		return m.parentDir()
	}
	fs := m.fsByID(pane)
	if fs == nil {
		return nil
	}
	return m.navigateTo(pane, fs.Child(target.path, entry.Name))
}

// requestQuit ends the session, asking first when there is something in
// flight to lose. Quitting mid-transfer leaves a partial file at whichever
// end was being written and nothing on screen to say so, which is worth one
// keypress to confirm — ctrl+c from the confirmation skips it for anyone who
// already knows.
func (m *Model) requestQuit() tea.Cmd {
	if m.queueBusy() {
		m.overlay = overlayQuitConfirm
		m.setStatus("transfers are still running — quit anyway?")
		return nil
	}
	return m.quitNow()
}

// quitNow ends the session unconditionally, closing the connection first so
// the server sees a clean disconnect rather than a dropped socket.
func (m *Model) quitNow() tea.Cmd {
	for _, path := range m.imageTempPaths {
		os.Remove(path)
	}
	m.imageTempPaths = nil
	if m.conn != nil {
		return tea.Sequence(closeConnCmd(m.conn), tea.Quit)
	}
	return tea.Quit
}

// toggleFilePaneFocus swaps focus between the two file panes. Tab is a
// two-way toggle rather than a three-way cycle through the transfers pane:
// the file panes are what a session is spent moving between, and making Tab
// pass through the queue on the way back cost a keystroke every time. The
// queue pane is still focusable — the bottom-tab keys 1-5 take focus there,
// R goes there on its own, and a mouse click still works — so nothing it
// owns became unreachable.
//
// Focus lands on local when the remote pane refuses it, which is what
// focusRemotePane already does while disconnected.
func (m *Model) toggleFilePaneFocus() {
	if m.focus == focusLocal {
		m.focusRemotePane()
		return
	}
	m.focus = focusLocal
}

// focusRemotePane moves focus to the remote pane, and reports whether it
// could. A disconnected remote pane has no filesystem behind it, and every
// action that reaches for one through fsByID gets a nil interface — so focus
// is refused rather than left pointing at a pane whose next keystroke would
// panic. clearConnection makes the same move in the other direction.
func (m *Model) focusRemotePane() bool {
	if !m.connected() {
		m.setError("not connected")
		return false
	}
	m.focus = focusRemote
	return true
}

// parentDir walks the focused pane up one level, doing nothing at the root.
func (m *Model) parentDir() tea.Cmd {
	pane, ok := m.focusedPaneID()
	if !ok {
		return nil
	}
	fs := m.fsByID(pane)
	if fs == nil {
		return nil
	}
	target := m.filePaneByID(pane)
	parent := fs.Parent(target.path)
	if parent == target.path {
		return nil
	}
	return m.navigateTo(pane, parent)
}

// toggleSelection marks or unmarks the entry under the cursor and advances
// to the next row, the same "toggle and move on" rhythm ranger/nnn/Midnight
// Commander use — repeated space presses select a run of files without
// needing a separate down keypress between each one. The caller's
// clampCursors afterward keeps this from walking past the last row.
func (m *Model) toggleSelection() {
	pane := m.focusedFilePane()
	if pane == nil {
		return
	}
	entry, ok := pane.current()
	if !ok {
		return
	}
	if isParentDirEntry(entry) {
		return
	}
	pane.selected[entry.Name] = !pane.selected[entry.Name]
	if !pane.selected[entry.Name] {
		delete(pane.selected, entry.Name)
	}
	m.moveCursor(1)
}

func (m *Model) clearSelection() {
	if pane := m.focusedFilePane(); pane != nil {
		pane.selected = map[string]bool{}
		m.setStatus("selection cleared")
	}
}

func (m *Model) selectAll() {
	if pane := m.focusedFilePane(); pane != nil {
		for _, entry := range pane.entries {
			if isParentDirEntry(entry) {
				continue
			}
			pane.selected[entry.Name] = true
		}
		m.setStatus(fmt.Sprintf("selected %d item(s)", len(pane.selected)))
	}
}

func (m *Model) toggleHidden() tea.Cmd {
	pane, ok := m.focusedPaneID()
	if !ok {
		return nil
	}
	target := m.filePaneByID(pane)
	target.showHidden = !target.showHidden
	m.setStatus("hidden files toggled")
	// Only the focused pane's setting changed, so only it needs re-reading.
	return m.requestListing(pane, target.path, listingRefresh)
}

func (m *Model) queueUpload() tea.Cmd {
	if !m.connected() {
		m.setError("not connected")
		return nil
	}
	if len(m.local.actionEntries()) == 0 {
		m.setError("nothing selected or highlighted locally")
		return nil
	}
	return m.queueTransfer(domain.Upload)
}

func (m *Model) queueDownload() tea.Cmd {
	if !m.connected() {
		m.setError("not connected")
		return nil
	}
	if len(m.remote.actionEntries()) == 0 {
		m.setError("nothing selected or highlighted remotely")
		return nil
	}
	return m.queueTransfer(domain.Download)
}

func (m *Model) queueFocusedTransfer() tea.Cmd {
	if m.focus == focusRemote {
		return m.queueTransfer(domain.Download)
	}
	return m.queueTransfer(domain.Upload)
}

// queueTransfer scans the focused pane's selection — walking any folder in
// it, and checking every file's destination for an existing conflict — and
// delivers the result as preflightScanMsg. Every queue action goes through
// this now, plain files included: a conflict can only be caught by looking
// at the destination side, and that's exactly what this scan already
// gathers the machinery to do (see beginPreflightScan). A selection with
// nothing to report — no folders, no conflicts — still reaches
// applyPreflightScan and queues immediately from there; the one-extra-List
// round trip that costs is the price of the feature actually working.
func (m *Model) queueTransfer(direction domain.TransferDirection) tea.Cmd {
	var entries []domain.Entry
	var srcBase, dstBase string
	var srcFS, dstFS vfs.FS
	var showHidden bool
	if direction == domain.Download {
		entries = m.remote.actionEntries()
		srcBase, srcFS = m.remote.path, m.remoteFS
		dstBase, dstFS = m.local.path, m.localFS
		showHidden = m.remote.showHidden
	} else {
		entries = m.local.actionEntries()
		srcBase, srcFS = m.local.path, m.localFS
		dstBase, dstFS = m.remote.path, m.remoteFS
		showHidden = m.local.showHidden
	}
	if len(entries) == 0 {
		return nil
	}
	return m.startPreflightScan(direction, entries, srcBase, dstBase, srcFS, dstFS, showHidden)
}

// defaultScanFileLimit bounds (by default) how many files one preflight scan will discover
// before giving up and reporting a lower bound instead (scan.truncated),
// so a pathological or enormous tree cannot make queuing a folder hang the
// UI or balloon memory.
const defaultScanFileLimit = 100000

// scanFileLimits is the Settings row's cycle order; 0 is unlimited.
var scanFileLimits = []int{10000, 50000, 100000, 500000, 1000000, 0}

// maxScanWorkers caps the Scan workers setting. FTP sessions pool only a few
// connections, so more than that just queue behind each other.
const maxScanWorkers = 8

// scanWorkerCount turns a ScanWorkers setting into a usable count: a missing
// or hand-edited-to-nonsense value falls back to the default.
func scanWorkerCount(n int) int {
	if n < 1 {
		return defaultScanWorkers
	}
	return min(n, maxScanWorkers)
}

// scanCap turns a ScanFileLimit setting into a count the scans can compare
// against: 0 (unlimited) becomes the largest int, and a negative value from
// a hand-edited config falls back to the default.
func scanCap(limit int) int {
	switch {
	case limit == 0:
		return math.MaxInt
	case limit < 0:
		return defaultScanFileLimit
	}
	return limit
}

// scanListAttempts is how many times one directory listing is tried before
// the walk gives up on that directory and moves on. Big servers drop or
// stall the odd LIST; one bad folder must not discard the whole scan.
const scanListAttempts = 3

// defaultConflictKey is the persisted name of the Settings conflict policy.
func (m Model) defaultConflictKey() string {
	if m.defaultConflictPolicy == nil {
		return ""
	}
	return conflictPolicyKey(*m.defaultConflictPolicy)
}

// effectiveConflictPolicy is the policy that resolves conflicts without
// asking: the session choice, else the Settings default, else nil (ask).
func (m Model) effectiveConflictPolicy() *conflictPolicy {
	if m.sessionConflictPolicy != nil {
		return m.sessionConflictPolicy
	}
	return m.defaultConflictPolicy
}

// listWithRetry lists dir with a per-attempt timeout, retrying transient
// failures. It returns early with the parent's error if parent is done.
func listWithRetry(parent context.Context, fs vfs.FS, dir string, showHidden bool) ([]domain.Entry, error) {
	var lastErr error
	for attempt := 1; attempt <= scanListAttempts; attempt++ {
		ctx, cancel := context.WithTimeout(parent, listTimeout)
		entries, err := fs.List(ctx, dir, showHidden)
		cancel()
		if err == nil {
			return entries, nil
		}
		lastErr = err
		if parent.Err() != nil {
			return nil, parent.Err()
		}
		select {
		case <-parent.Done():
			return nil, parent.Err()
		case <-time.After(time.Duration(attempt) * 500 * time.Millisecond):
		}
	}
	return nil, lastErr
}

// preflightFile is one file discovered while walking a folder queued for
// transfer — everything queueTransfer needs to turn it into a
// domain.Transfer once the scan is confirmed. conflict is non-nil when dst
// already exists, holding what's actually there.
type preflightFile struct {
	src, dst string
	name     string
	size     int64
	modified time.Time
	conflict *domain.Entry
	// resolution is set once the conflict overlay has decided what to do
	// with this file — nil until then. Meaningless when conflict is nil.
	resolution *conflictPolicy
}

// preflightScan is the result of walking every folder in a queueTransfer
// selection plus checking every file's destination, held in Model.preflight
// and shown as overlayPreflight (no conflicts, just a folder summary) or
// overlayConflict (some files already exist) before any of it is actually
// queued.
type preflightScan struct {
	direction  domain.TransferDirection
	files      []preflightFile
	folders    int
	totalBytes int64
	truncated  bool // hit the scan file limit; files/totalBytes are a lower bound
	cursor     int  // selects a policy row in overlayConflict
	// skippedLinks counts symlinks pointing at directories that the walk
	// left alone. They cannot be queued: transfer.Engine moves file bytes and
	// vfs.FS has no way to recreate a link, so queuing one only produced a
	// transfer that failed at open. Following one instead is worse — a link
	// back up its own tree would drive the walk until it hit the cap.
	skippedLinks int
	// failedDirs counts source folders that still could not be listed after
	// retries; their contents are missing from the scan. firstFailure names
	// the first one.
	failedDirs   int
	firstFailure string
	// streamed counts files already handed to the queue in batches, for a
	// streaming scan whose final message carries no files of its own.
	streamed int

	// dstFS and siblings exist only to resolve a Rename: dstFS builds the
	// renamed path, siblings (destination dir -> name -> entry) is what a
	// candidate name must avoid colliding with.
	dstFS    vfs.FS
	siblings map[string]map[string]domain.Entry
}

// hasConflicts reports whether any file in the scan already exists at its
// destination.
func (s *preflightScan) hasConflicts() bool {
	return s.conflictCount() > 0
}

// conflictCount is how many files in the scan already exist at their
// destination.
func (s *preflightScan) conflictCount() int {
	n := 0
	for _, f := range s.files {
		if f.conflict != nil {
			n++
		}
	}
	return n
}

// moveCursor steps the conflict overlay's policy row, wrapping.
func (s *preflightScan) moveCursor(delta int) {
	n := int(conflictPolicyCount)
	s.cursor = ((s.cursor+delta)%n + n) % n
}

// resolvedConflictCount is how many of the scan's conflicts already have a
// resolution — for the overlay's "file X of Y" progress line.
func (s *preflightScan) resolvedConflictCount() int {
	n := 0
	for _, f := range s.files {
		if f.conflict != nil && f.resolution != nil {
			n++
		}
	}
	return n
}

// currentConflictIndex is the first file with a conflict still waiting on a
// resolution — the one overlayConflict is asking about right now. -1 once
// every conflict has one.
func (s *preflightScan) currentConflictIndex() int {
	for i, f := range s.files {
		if f.conflict != nil && f.resolution == nil {
			return i
		}
	}
	return -1
}

// resolveCurrent assigns policy to the conflict currentConflictIndex points
// at and reports whether any conflict is still unresolved afterward — the
// caller's cue to keep the overlay open on the next one rather than commit.
func (s *preflightScan) resolveCurrent(policy conflictPolicy) bool {
	idx := s.currentConflictIndex()
	if idx < 0 {
		return false
	}
	s.files[idx].resolution = &policy
	return s.currentConflictIndex() >= 0
}

// resolveAllRemaining assigns policy to every conflict that doesn't already
// have a resolution — the "apply to all" and remembered-session paths.
func (s *preflightScan) resolveAllRemaining(policy conflictPolicy) {
	for i := range s.files {
		if s.files[i].conflict != nil && s.files[i].resolution == nil {
			p := policy
			s.files[i].resolution = &p
		}
	}
}

// preflightBatchMsg carries files a streaming scan has discovered so far,
// already checked for destination conflicts, to be queued right away.
type preflightBatchMsg struct {
	scan  preflightScan
	token int
}

// preflightScanMsg reports beginPreflightScan's result.
type preflightScanMsg struct {
	scan  preflightScan
	err   error
	token int
}

// beginPreflightScan walks every directory in entries with srcFS.List
// (plain files need no walk — their size is already known from the
// listing), then checks every resulting file's destination directory for an
// existing entry of the same name, and delivers the result as
// preflightScanMsg. It is the only path any file is ever queued through —
// even a lone plain file with no conflict takes this route now, so
// applyPreflightScan is the one place that decides whether that means an
// instant queue, a folder-summary confirm, or a conflict prompt.
//
// transfer.Engine has no folder-copy primitive, so every file a folder
// queue action ever moves is flattened into an ordinary domain.Transfer
// here first, in the UI, which is where the queue has always lived (see
// Design Notes). EntrySymlink is queued as a leaf, matching
// entry.IsDir()'s existing semantics elsewhere — never followed, so a
// symlink cannot turn the walk into a cycle.
func (m *Model) beginPreflightScan(direction domain.TransferDirection, entries []domain.Entry, srcBase, dstBase string, srcFS, dstFS vfs.FS, showHidden bool) tea.Cmd {
	m.setStatus("scanning…")
	return func() tea.Msg {
		return runPreflightScan(direction, entries, srcBase, dstBase, srcFS, dstFS, showHidden, scanCap(m.scanFileLimit), scanWorkerCount(m.scanWorkers), nil, nil, nil, 0)
	}
}

// startPreflightScan streams batched discoveries to the UI while preserving
// beginPreflightScan as the synchronous command used by focused tests.
func (m *Model) startPreflightScan(direction domain.TransferDirection, entries []domain.Entry, srcBase, dstBase string, srcFS, dstFS vfs.FS, showHidden bool) tea.Cmd {
	m.setStatus("scanning…")
	title := "Preparing upload"
	if direction == domain.Download {
		title = "Preparing download"
	}
	ctx, token, tick := m.startScan(title, "Scanning source")
	// With a conflict policy chosen up front there is nothing to ask, so a
	// folder transfer queues files as the walk finds them instead of making
	// the user wait for the whole tree.
	stream := m.effectiveConflictPolicy() != nil
	if stream {
		hasDir := false
		for _, e := range entries {
			hasDir = hasDir || e.IsDir()
		}
		stream = hasDir
	}
	events := make(chan tea.Msg, 1)
	m.scanEvents = events
	limit := scanCap(m.scanFileLimit)
	workers := scanWorkerCount(m.scanWorkers)
	go func() {
		defer close(events)
		report := func(progress scanProgressMsg) {
			select {
			case events <- progress:
			default: // a newer snapshot is more useful than an old one
			}
		}
		var batch func(preflightScan)
		if stream {
			batch = func(b preflightScan) {
				select {
				case events <- preflightBatchMsg{scan: b, token: token}:
				case <-ctx.Done():
				}
			}
		}
		events <- runPreflightScan(direction, entries, srcBase, dstBase, srcFS, dstFS, showHidden, limit, workers, report, batch, ctx, token)
	}()
	return tea.Batch(waitForScanEvent(events), tick)
}

func runPreflightScan(direction domain.TransferDirection, entries []domain.Entry, srcBase, dstBase string, srcFS, dstFS vfs.FS, showHidden bool, limit, workers int, report func(scanProgressMsg), batch func(preflightScan), parent context.Context, token int) preflightScanMsg {
	if parent == nil {
		parent = context.Background()
	}
	ctx := parent

	scan := preflightScan{direction: direction, dstFS: dstFS}
	// A streaming walk hands each directory's files to batch and forgets
	// them, so memory and the cap only matter for the buffered path.
	streaming := batch != nil
	total := 0 // files discovered, buffered or streamed
	emit := func(phase, current string) {
		if report != nil {
			report(scanProgressMsg{token: token, phase: phase, files: total, folders: scan.folders, bytes: scan.totalBytes, current: current})
		}
	}
	// flush checks the pending files' destinations and ships them to the
	// queue. Only used when streaming.
	flush := func() {
		if len(scan.files) == 0 {
			return
		}
		b := preflightScan{direction: direction, dstFS: dstFS, files: scan.files}
		checkDestinations(ctx, &b)
		scan.failedDirs += b.failedDirs
		if scan.firstFailure == "" {
			scan.firstFailure = b.firstFailure
		}
		scan.streamed += len(b.files)
		scan.files = nil
		batch(b)
	}
	type walkItem struct{ srcPath, dstPath string }
	var stack []walkItem
	for _, entry := range entries {
		srcPath, dstPath := srcFS.Child(srcBase, entry.Name), dstFS.Child(dstBase, entry.Name)
		if entry.IsDir() {
			scan.folders++
			stack = append(stack, walkItem{srcPath, dstPath})
			continue
		}
		if entry.LinksToDir {
			scan.skippedLinks++
			continue
		}
		scan.files = append(scan.files, preflightFile{src: srcPath, dst: dstPath, name: entry.Name, size: entry.Size, modified: entry.Modified})
		scan.totalBytes += entry.Size
		total++
	}
	emit("Scanning source for transfer", srcBase)
	if streaming {
		flush()
	}

	var scanErr error
	var unlisted int
	if !streaming && len(scan.files) >= limit {
		scan.truncated = true
		stack = nil
	}
	unlisted = walkParallel(ctx, stack, workers,
		func(c context.Context, item walkItem) ([]domain.Entry, error) {
			return listWithRetry(c, srcFS, item.srcPath, showHidden)
		},
		func(item walkItem, children []domain.Entry, err error) ([]walkItem, bool) {
			if err != nil {
				if ctx.Err() != nil {
					scanErr = fmt.Errorf("scan %s: %w", item.srcPath, err)
					return nil, true
				}
				// One folder that will not list is skipped and reported, not
				// allowed to throw away everything found so far.
				scan.failedDirs++
				if scan.firstFailure == "" {
					scan.firstFailure = fmt.Sprintf("%s: %v", item.srcPath, err)
				}
				emit("Scanning source for transfer", item.srcPath)
				return nil, false
			}
			var next []walkItem
			for _, child := range children {
				childSrc, childDst := srcFS.Child(item.srcPath, child.Name), dstFS.Child(item.dstPath, child.Name)
				if child.IsDir() {
					scan.folders++
					next = append(next, walkItem{childSrc, childDst})
					continue
				}
				if child.LinksToDir {
					scan.skippedLinks++
					continue
				}
				if !streaming && len(scan.files) >= limit {
					scan.truncated = true
					break
				}
				scan.files = append(scan.files, preflightFile{src: childSrc, dst: childDst, name: child.Name, size: child.Size, modified: child.Modified})
				scan.totalBytes += child.Size
				total++
			}
			if streaming {
				flush()
			}
			emit("Scanning source for transfer", item.srcPath)
			return next, !streaming && len(scan.files) >= limit
		})
	if scanErr != nil {
		return preflightScanMsg{err: scanErr, token: token}
	}
	if ctx.Err() != nil {
		return preflightScanMsg{err: fmt.Errorf("scan %s: %w", srcBase, ctx.Err()), token: token}
	}
	if unlisted > 0 {
		scan.truncated = true
	}
	if streaming {
		return preflightScanMsg{scan: scan, token: token}
	}

	emit("Checking destination conflicts", dstBase)
	checkDestinations(ctx, &scan)
	return preflightScanMsg{scan: scan, token: token}
}

// checkDestinations finds which of scan.files already exist at their
// destination. Grouped by destination directory so each one is listed at
// most once, however many files land in it. A directory that does not exist
// yet — a nested folder destination not yet created — just means nothing
// conflicts there. One that exists but cannot be listed is different: its
// files are dropped from the scan and counted in failedDirs, because queuing
// them as new would overwrite whatever is already there without a prompt.
func checkDestinations(ctx context.Context, scan *preflightScan) {
	byDir := map[string][]int{}
	for i, f := range scan.files {
		dir := scan.dstFS.Parent(f.dst)
		byDir[dir] = append(byDir[dir], i)
	}
	scan.siblings = make(map[string]map[string]domain.Entry, len(byDir))
	lister := newDestLister(ctx, scan.dstFS)
	drop := map[int]bool{}
	for dir, indices := range byDir {
		listed, exists, err := lister.list(dir)
		if err != nil {
			for _, i := range indices {
				drop[i] = true
			}
			scan.failedDirs++
			if scan.firstFailure == "" {
				scan.firstFailure = fmt.Sprintf("destination %s: %v", dir, err)
			}
			continue
		}
		if !exists {
			continue
		}
		byName := make(map[string]domain.Entry, len(listed))
		for _, e := range listed {
			byName[e.Name] = e
		}
		scan.siblings[dir] = byName
		for _, i := range indices {
			if hit, ok := byName[scan.files[i].name]; ok {
				entry := hit
				scan.files[i].conflict = &entry
			}
		}
	}
	if len(drop) > 0 {
		kept := scan.files[:0]
		for i, f := range scan.files {
			if drop[i] {
				scan.totalBytes -= f.size
				continue
			}
			kept = append(kept, f)
		}
		scan.files = kept
	}
}

// applyPreflightScan folds a completed scan into the model. An error is
// reported directly; an empty result (every selected folder was empty, and
// the selection had no plain files) needs no confirmation and is reported
// directly too. Otherwise: no conflicts and a folder was involved opens
// overlayPreflight to confirm the summary, exactly as before; no conflicts
// and no folder queues instantly, exactly as before; any conflict either
// resolves immediately against a remembered sessionConflictPolicy, or opens
// overlayConflict to ask.
func (m *Model) applyPreflightScan(msg preflightScanMsg) {
	if msg.err != nil {
		m.setError(fmt.Sprintf("scan: %v", msg.err))
		return
	}
	if msg.scan.streamed > 0 {
		// Files were queued batch by batch while scanning; only the summary
		// is left to report.
		summary := fmt.Sprintf("queued %d transfer(s) from %d folder(s)", m.streamQueued, msg.scan.folders)
		if msg.scan.failedDirs > 0 {
			summary += fmt.Sprintf(" — %d folder(s) could not be listed (%s)", msg.scan.failedDirs, msg.scan.firstFailure)
		}
		m.streamQueued = 0
		m.setStatus(summary)
		return
	}
	if len(msg.scan.files) == 0 {
		if msg.scan.failedDirs > 0 {
			m.setError(fmt.Sprintf("scan: %d folder(s) could not be listed (%s)", msg.scan.failedDirs, msg.scan.firstFailure))
			return
		}
		if msg.scan.skippedLinks > 0 {
			m.setStatus(fmt.Sprintf("nothing to queue — skipped %d linked folder(s)", msg.scan.skippedLinks))
			return
		}
		m.setStatus(fmt.Sprintf("%d empty folder(s), nothing to queue", msg.scan.folders))
		return
	}
	scan := msg.scan
	if !scan.hasConflicts() {
		if scan.folders > 0 {
			m.preflight = &scan
			m.overlay = overlayPreflight
			return
		}
		m.commitScan(scan)
		return
	}
	if policy := m.effectiveConflictPolicy(); policy != nil {
		scan.resolveAllRemaining(*policy)
		m.commitScan(scan)
		return
	}
	m.preflight = &scan
	m.overlay = overlayConflict
}

// confirmPreflightQueue queues every file the last preflight scan found and
// clears it. Only reachable from the overlayPreflight confirm key (the
// no-conflicts, folder-summary path), so m.preflight is never nil in
// practice, but the check keeps it safe regardless.
func (m *Model) confirmPreflightQueue() tea.Cmd {
	if m.preflight == nil {
		return nil
	}
	scan := m.preflight
	m.preflight = nil
	m.commitScan(*scan)
	return nil
}

// adjustMaxParallel changes how many transfers run at once, clamped to
// [1, maxParallelCap]. Raising it can immediately start transfers that were
// sitting in Queued waiting for a slot, so it calls startQueuedTransfers;
// lowering it never stops one already Active, since Runner has no pause —
// active transfers stay running until the queue naturally has fewer than the
// new cap.
func (m *Model) adjustMaxParallel(delta int) tea.Cmd {
	m.maxParallel = min(maxParallelCap, max(1, m.maxParallel+delta))
	m.setStatus(fmt.Sprintf("parallel transfers: %d", m.maxParallel))
	m.startQueuedTransfers()
	return m.persist()
}

// startQueuedTransfers promotes queued transfers to active, up to maxParallel,
// handing each one to the engine. Nothing else moves a transfer forward: all
// progress after this point arrives as transfer.Event.
func (m *Model) startQueuedTransfers() {
	if !m.connected() {
		return
	}
	// A paused or probing queue is one the connectivity check is holding back
	// because the link looks dead. Nothing starts until a probe says otherwise,
	// so a dead link fails one batch's worth of files instead of the whole
	// queue.
	if m.connectivity.phase != connectivityIdle {
		return
	}
	active := countStatus(m.transfers, domain.Active)
	for i := range m.transfers {
		if active >= m.maxParallel {
			return
		}
		if m.transfers[i].Status != domain.Queued {
			continue
		}
		m.transfers[i].Status = domain.Active
		m.transfers[i].StartedAt = time.Now()
		m.transfers[i].Message = "transferring"
		m.engine.Start(transfer.Request{
			ID:          m.transfers[i].ID,
			Direction:   m.transfers[i].Direction,
			Source:      m.transfers[i].Source,
			Destination: m.transfers[i].Destination,
			Size:        m.transfers[i].BytesTotal,
			Offset:      m.transfers[i].ResumeFrom,
		})
		active++
	}
}

// applyTransferEvent folds one engine event into the queue row it belongs to.
// Events for unknown IDs are ignored: the engine may still be draining a
// transfer the UI has already forgotten. It returns a command only for the
// one event that has follow-up work: a completion, when checksum
// verification is switched on.
func (m *Model) applyTransferEvent(event transfer.Event) tea.Cmd {
	index := m.transferIndex(event.ID)
	if index < 0 {
		return nil
	}
	row := &m.transfers[index]
	// Only clamp against a total worth trusting. A listing can report a size
	// of 0 for a file that turns out not to be empty (an FTP LIST parser
	// that could not tell, say); clamping BytesDone to that 0 would freeze
	// the row's progress at 0 for the whole transfer instead of tracking
	// what is actually moving.
	if row.BytesTotal > 0 {
		row.BytesDone = min(event.BytesDone, row.BytesTotal)
	} else {
		row.BytesDone = event.BytesDone
	}
	switch event.Kind {
	case transfer.Progress:
		row.Status = domain.Active
		row.Message = "transferring"
	case transfer.Completed:
		if row.BytesTotal > 0 {
			row.BytesDone = row.BytesTotal
		}
		row.Status = domain.Done
		row.FinishedAt = time.Now()
		row.Message = "complete"
		if m.verifyChecksums {
			row.Message = verifyingMessage
			if m.statsSampling {
				m.sampleStats(time.Now())
			}
			return m.beginVerify(*row)
		}
		if m.statsSampling {
			m.sampleStats(time.Now())
		}
	case transfer.Failed:
		row.Status = domain.Failed
		row.FinishedAt = time.Now()
		row.Message = failureMessage(event.Err)
		m.setError(fmt.Sprintf("transfer %d failed: %s", row.ID, row.Message))
	case transfer.Canceled:
		// Canceled transfers share the Failed tab — there is no tab of their
		// own — but keep their own status distinct from Failed so
		// retrySelectedTransfer, and the user reading the row, can tell a
		// cancellation apart from a real failure.
		row.Status = domain.Canceled
		row.FinishedAt = time.Now()
		row.Message = "canceled"
		m.appendLog(fmt.Sprintf("transfer %d canceled", row.ID))
	}
	return nil
}

// bottomTabHasRows reports whether the current bottom tab shows selectable
// domain.Transfer rows — false for tabLog (scrolls raw text) and tabStats
// (renders a fixed graph), both of which own their own scroll/cursor
// handling instead of the shared row cursor.
func (m Model) bottomTabHasRows() bool {
	return m.bottomTab != tabLog && m.bottomTab != tabStats
}

// bottomTabFilter reports whether a transfer belongs in the currently
// selected bottom-pane tab. tabQueue deliberately excludes Done: a transfer
// that finishes simply stops matching Queue's filter on its very next
// render and lives on only in tabHistory from then on — that is the whole
// of "aging" a completed transfer out of the live queue, no timer involved.
func (m Model) bottomTabFilter() func(domain.Transfer) bool {
	switch m.bottomTab {
	case tabQueue:
		return func(t domain.Transfer) bool { return t.Status == domain.Queued || t.Status == domain.Active }
	case tabFailed:
		return func(t domain.Transfer) bool { return t.Status == domain.Failed || t.Status == domain.Canceled }
	case tabHistory:
		return func(t domain.Transfer) bool { return t.Status == domain.Done }
	default:
		return func(domain.Transfer) bool { return false }
	}
}

// bottomTabTransfers returns the transfers belonging to the current
// bottom-pane tab, in queue order — the single source of truth both
// rendering (renderBottomPane, bottomRowCount) and row targeting
// (bottomCursor, cancelActiveTransfers, retrySelectedTransfer) go through,
// so a row's on-screen position and what x/R act on can never disagree.
func (m Model) bottomTabTransfers() []domain.Transfer {
	keep := m.bottomTabFilter()
	rows := make([]domain.Transfer, 0, len(m.transfers))
	for _, t := range m.transfers {
		if keep(t) {
			rows = append(rows, t)
		}
	}
	return rows
}

// cancelActiveTransfers stops transfers. With the queue pane focused on a
// transfer tab (not tabLog, which has no rows), it targets only the row
// under bottomCursor; otherwise — including from a file pane, or from the
// queue pane on tabLog — it is the original all-or-nothing behavior and
// stops everything in flight.
func (m *Model) cancelActiveTransfers() {
	if !m.connected() {
		m.setError("not connected")
		return
	}
	if m.focus == focusQueue && m.bottomTabHasRows() {
		m.cancelTransferAt(m.bottomCursor)
		return
	}
	ids := make([]int, 0, len(m.transfers))
	for _, row := range m.transfers {
		if row.Status == domain.Active {
			ids = append(ids, row.ID)
		}
	}
	if len(ids) == 0 {
		m.setError("no active transfers to cancel")
		return
	}
	for _, id := range ids {
		m.engine.Cancel(id)
	}
	m.setStatus(fmt.Sprintf("cancelling %d transfer(s)", len(ids)))
}

// cancelTransferAt cancels or drops the transfer at index within the
// current tab's rows (see bottomTabTransfers): an Active one is canceled
// through the engine, like the all-active path; a Queued one is simply
// removed, since it was never handed to the engine in the first place and
// there is nothing to cancel. Anything else under the cursor (Done, Failed,
// Canceled) is left alone — x has nothing to do to a row already finished.
func (m *Model) cancelTransferAt(index int) {
	rows := m.bottomTabTransfers()
	if index < 0 || index >= len(rows) {
		m.setError("no transfer selected")
		return
	}
	target := rows[index]
	switch target.Status {
	case domain.Active:
		m.engine.Cancel(target.ID)
		m.setStatus(fmt.Sprintf("cancelling transfer %d", target.ID))
	case domain.Queued:
		if i := m.transferIndex(target.ID); i >= 0 {
			m.transfers = append(m.transfers[:i], m.transfers[i+1:]...)
		}
		m.setStatus(fmt.Sprintf("removed queued transfer %d", target.ID))
	default:
		m.setError("selected transfer is not active or queued")
	}
}

// reachFailedTransfer puts focus and the row cursor somewhere R can act,
// and reports whether it found anywhere to go. Already on a failed row it
// changes nothing, so repeated presses retry whatever the user is pointing
// at rather than snapping back to the first failure every time.
//
// Otherwise it moves focus to the queue and looks for a retryable row: on
// the current tab first, so R stays where the user is looking when that tab
// has one, and only then falling back to tabFailed, which by definition
// holds every Failed and Canceled transfer.
func (m *Model) reachFailedTransfer() bool {
	retryable := func(t domain.Transfer) bool {
		return t.Status == domain.Failed || t.Status == domain.Canceled
	}
	firstRetryable := func() int {
		for i, row := range m.bottomTabTransfers() {
			if retryable(row) {
				return i
			}
		}
		return -1
	}

	if m.focus == focusQueue && m.bottomTabHasRows() {
		rows := m.bottomTabTransfers()
		if m.bottomCursor >= 0 && m.bottomCursor < len(rows) && retryable(rows[m.bottomCursor]) {
			return true
		}
	}

	m.focus = focusQueue
	if m.bottomTabHasRows() {
		if i := firstRetryable(); i >= 0 {
			m.bottomCursor = i
			return true
		}
	}
	if m.bottomTab != tabFailed {
		// tabFailed is neither tabLog nor tabStats, so this never has a
		// command to run.
		m.setBottomTab(tabFailed)
		if i := firstRetryable(); i >= 0 {
			m.bottomCursor = i
			return true
		}
	}
	return false
}

// retrySelectedTransfer re-queues the Failed or Canceled transfer under
// bottomCursor as a brand new Transfer — fresh ID, zeroed progress — rather
// than mutating the original row in place, so the original stays in the
// Failed tab as a record of what happened while the retry runs its own
// course as a normal queued transfer.
//
// Pressed from a file pane it takes focus to the queue itself rather than
// refusing — see reachFailedTransfer. Tab no longer passes through the
// transfers pane, so "focus the queue first, then press R" would have made
// retry a two-step no one would guess at.
func (m *Model) retrySelectedTransfer() tea.Cmd {
	if !m.connected() {
		m.setError("not connected")
		return nil
	}
	if !m.reachFailedTransfer() {
		m.setError("nothing to retry")
		return nil
	}
	rows := m.bottomTabTransfers()
	if m.bottomCursor < 0 || m.bottomCursor >= len(rows) {
		m.setError("no transfer selected")
		return nil
	}
	target := rows[m.bottomCursor]
	if target.Status != domain.Failed && target.Status != domain.Canceled {
		m.setError("selected transfer did not fail")
		return nil
	}
	if !m.onCurrentServer(target) {
		m.setError(fmt.Sprintf("transfer %d was queued on another server — connect to it to retry", target.ID))
		return nil
	}
	if !m.queueBusy() {
		m.queueBatchStartID = m.nextTransferID
		m.queueBatchActive = true
	}
	m.transfers = append(m.transfers, domain.Transfer{
		ID:          m.nextTransferID,
		Direction:   target.Direction,
		Source:      target.Source,
		Destination: target.Destination,
		BytesTotal:  target.BytesTotal,
		Status:      domain.Queued,
		Message:     "queued",
		Protocol:    m.target.Protocol,
		Server:      m.transferServer(),
	})
	m.nextTransferID++
	m.setStatus(fmt.Sprintf("retrying transfer %d as %d", target.ID, m.nextTransferID-1))
	m.startQueuedTransfers()
	return nil
}

func (m Model) transferIndex(id int) int {
	for i := range m.transfers {
		if m.transfers[i].ID == id {
			return i
		}
	}
	return -1
}

func failureMessage(err error) string {
	if err == nil {
		return "failed"
	}
	return err.Error()
}

func (m *Model) focusedFilePane() *filePane {
	switch m.focus {
	case focusLocal:
		return &m.local
	case focusRemote:
		return &m.remote
	default:
		return nil
	}
}

// clampCursors keeps every cursor — both file panes' and the transfers
// pane's row cursor — within bounds after whatever the last key did. It
// runs after every keypress, not just navigation, since actions like
// dropping a queued transfer or switching tabs can shrink the list a
// cursor was pointing into.
func (m *Model) clampCursors() {
	visible := m.filePaneVisibleRows()
	m.local.clamp(visible)
	m.remote.clamp(visible)
	m.clampBottomCursor()
}

// clampBottomCursor keeps bottomCursor inside the current tab's row count
// and scrolls bottomOffset to follow it into view — the same shape as
// filePane.clamp, over bottomTabTransfers() instead of a filePane's
// entries. tabLog has no rows to select, and owns bottomOffset itself
// (settleBottomOffset/clampBottomOffset, driven by bottomRowCount), so this
// leaves it alone entirely.
func (m *Model) clampBottomCursor() {
	if !m.bottomTabHasRows() {
		return
	}
	rows := len(m.bottomTabTransfers())
	visible := max(1, m.bottomVisibleRows())
	m.bottomCursor = min(max(0, m.bottomCursor), max(0, rows-1))
	if m.bottomCursor < m.bottomOffset {
		m.bottomOffset = m.bottomCursor
	}
	if m.bottomCursor >= m.bottomOffset+visible {
		m.bottomOffset = m.bottomCursor - visible + 1
	}
	m.bottomOffset = min(m.bottomOffset, max(0, rows-visible))
	m.bottomOffset = max(0, m.bottomOffset)
}

// setBottomTab switches the focused bottom-pane tab and resets its scroll
// position and row cursor. The log tab opens scrolled to the latest
// entries, matching a tail view; the transfer tabs open scrolled to the top.
//
// Opening tabStats deliberately does nothing to the sampling: it runs for as
// long as the connection does (see startStatsSampling), so the graph shown
// here is continuous across tab switches rather than restarting empty every
// time the user looks back at it.
func (m *Model) setBottomTab(tab bottomTab) {
	m.bottomTab = tab
	m.bottomCursor = 0
	if tab == tabLog {
		m.bottomOffset = max(0, len(m.logs)-m.bottomVisibleRows())
	} else {
		m.bottomOffset = 0
	}
}

func (m *Model) clampBottomOffset() {
	m.bottomOffset = min(m.bottomOffset, max(0, m.bottomRowCount()-m.bottomVisibleRows()))
	m.bottomOffset = max(0, m.bottomOffset)
}

// isAtBottomPane reports whether the bottom pane is currently scrolled all
// the way down for its tab, i.e. showing the latest rows.
func (m Model) isAtBottomPane() bool {
	return m.bottomOffset >= max(0, m.bottomRowCount()-m.bottomVisibleRows())
}

// settleBottomOffset re-clamps the scroll offset after the row count for the
// current tab may have changed. If the pane was already scrolled to the
// bottom, it stays pinned there (auto-follow) so new transfer activity or
// log lines stay visible; otherwise it's just clamped to the valid range.
func (m *Model) settleBottomOffset(wasAtBottom bool) {
	if wasAtBottom {
		m.bottomOffset = max(0, m.bottomRowCount()-m.bottomVisibleRows())
		return
	}
	m.clampBottomOffset()
}

func (m *Model) cursorFromMouse(pane *filePane, y int) {
	row := y - firstFileRow
	if row < 0 {
		return
	}
	pane.cursor = pane.offset + row
	pane.clamp(m.filePaneVisibleRows())
}

// wheelScrollRows is how many rows one mouse-wheel notch scrolls a pane.
const wheelScrollRows = 3

// scrollBy scrolls the window by delta rows (negative is up) and, if that
// leaves the cursor outside it, pulls the cursor to the nearest visible
// row. The cursor only moves when it has to, so a wheel never changes what
// enter acts on while that row is still on screen.
func (p *filePane) scrollBy(delta, visible int) {
	visible = max(1, visible)
	p.offset = min(max(0, p.offset+delta), max(0, len(p.entries)-visible))
	p.cursor = min(max(p.cursor, p.offset), p.offset+visible-1)
	p.cursor = min(max(0, p.cursor), max(0, len(p.entries)-1))
}

// scrollBottom is the wheel over the transfers pane: it scrolls the log, or
// the rows of a transfer tab, and leaves the fixed Stats view alone.
func (m *Model) scrollBottom(delta int) {
	switch {
	case m.bottomTab == tabStats:
	case !m.bottomTabHasRows():
		m.bottomOffset += delta
		m.clampBottomOffset()
	default:
		visible := max(1, m.bottomVisibleRows())
		m.bottomOffset += delta
		m.clampBottomOffset()
		m.bottomCursor = min(max(m.bottomCursor, m.bottomOffset), m.bottomOffset+visible-1)
		m.clampBottomCursor()
	}
}

// pageRows is how many rows a full page is in the focused pane.
func (m Model) pageRows() int {
	if m.focus == focusQueue {
		return max(1, m.bottomVisibleRows())
	}
	return m.filePaneVisibleRows()
}

// jumpCursor moves the focused pane to its first row, or its last when end
// is set. The Log tab scrolls to its top or bottom; Stats has nothing to
// move.
func (m *Model) jumpCursor(end bool) {
	last := func(n int) int {
		if end {
			return max(0, n-1)
		}
		return 0
	}
	switch m.focus {
	case focusLocal:
		m.local.cursor = last(len(m.local.entries))
	case focusRemote:
		m.remote.cursor = last(len(m.remote.entries))
	case focusQueue:
		switch {
		case m.bottomTab == tabStats:
		case !m.bottomTabHasRows():
			m.bottomOffset = 0
			if end {
				m.bottomOffset = max(0, m.bottomRowCount()-m.bottomVisibleRows())
			}
		default:
			m.bottomCursor = last(len(m.bottomTabTransfers()))
		}
	}
}

func (m *Model) setStatus(value string) {
	m.status, m.statusErr = value, false
}

func (m *Model) setError(value string) {
	m.status, m.statusErr = value, true
	m.appendLog("error: " + value)
}

// maxLogLines bounds the Log tab. It could be unbounded while the only writers
// were connects, cancels and errors; a recursive delete streams a line per
// removed file, which turns that into a real leak on a large tree.
const maxLogLines = 5000

// appendLog adds lines to the Log tab, dropping the oldest once it is full.
func (m *Model) appendLog(lines ...string) {
	if len(lines) == 0 {
		return
	}
	m.logs = append(m.logs, lines...)
	if excess := len(m.logs) - maxLogLines; excess > 0 {
		m.logs = append(m.logs[:0], m.logs[excess:]...)
	}
}

func (p *filePane) current() (domain.Entry, bool) {
	if p.cursor < 0 || p.cursor >= len(p.entries) {
		return domain.Entry{}, false
	}
	return p.entries[p.cursor], true
}

// clamp keeps the cursor inside the entry list and scrolls the offset so the
// cursor stays within the visible window, where visible is how many entry rows
// the pane can actually draw at the current terminal size.
func (p *filePane) clamp(visible int) {
	visible = max(1, visible)
	p.cursor = min(max(0, p.cursor), max(0, len(p.entries)-1))
	if p.cursor < p.offset {
		p.offset = p.cursor
	}
	if p.cursor >= p.offset+visible {
		p.offset = p.cursor - visible + 1
	}
	p.offset = min(p.offset, max(0, len(p.entries)-visible))
	p.offset = max(0, p.offset)
}

// reset returns a pane to the top of a freshly entered directory and drops
// the previous directory's selection.
func (p *filePane) reset() {
	p.cursor, p.offset = 0, 0
	p.selected = map[string]bool{}
}

func (p filePane) actionEntries() []domain.Entry {
	if len(p.selected) == 0 {
		entry, ok := p.current()
		if !ok || isParentDirEntry(entry) {
			return nil
		}
		return []domain.Entry{entry}
	}
	entries := make([]domain.Entry, 0, len(p.selected))
	for _, entry := range p.entries {
		if p.selected[entry.Name] && !isParentDirEntry(entry) {
			entries = append(entries, entry)
		}
	}
	return entries
}

// waitForTransferEvent blocks a command goroutine on the engine's event
// channel and delivers the next event as a message. Update re-issues it after
// each event, which is the standard Bubble Tea way to pump an external stream.
func waitForTransferEvent(events <-chan transfer.Event) tea.Cmd {
	return func() tea.Msg {
		event, ok := <-events
		if !ok {
			return transferStreamClosed{}
		}
		return event
	}
}

func short(value string, width int) string {
	return ansi.Truncate(value, max(1, width), "…")
}
