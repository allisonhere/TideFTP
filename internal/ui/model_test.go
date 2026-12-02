package ui

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/allisonhere/tideui"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"tideftp/internal/config"
	"tideftp/internal/domain"
	"tideftp/internal/fakefs"
	"tideftp/internal/localfs"
	"tideftp/internal/session"
	"tideftp/internal/transfer"
	"tideftp/internal/vfs"
)

// testTarget is the profile the test dialer answers for.
var testTarget = session.Target{Name: "test", Protocol: "sftp", Host: "test.local", User: "allie", StartPath: "/public_html"}

// stubConn is a session.Conn over adapters the test supplies, so UI tests can
// drive a connection without any real dialing. drop ends it as a server going
// away would.
type stubConn struct {
	fs     vfs.FS
	engine transfer.Engine
	done   chan error
	once   sync.Once
	closed bool
}

func (c *stubConn) FS() vfs.FS              { return c.fs }
func (c *stubConn) Engine() transfer.Engine { return c.engine }
func (c *stubConn) Done() <-chan error      { return c.done }

func (c *stubConn) Close() error {
	c.closed = true
	c.end(nil)
	return nil
}

func (c *stubConn) drop(err error) { c.end(err) }

func (c *stubConn) end(reason error) {
	c.once.Do(func() {
		c.done <- reason
		close(c.done)
	})
}

// stubDialer hands out stubConns, or fails with err when one is set.
type stubDialer struct {
	fs     vfs.FS
	engine transfer.Engine
	err    error
	calls  []session.Target
	creds  []session.Credentials
	conns  []*stubConn
}

func (d *stubDialer) Dial(_ context.Context, target session.Target, creds session.Credentials) (session.Conn, error) {
	d.calls = append(d.calls, target)
	d.creds = append(d.creds, creds)
	if d.err != nil {
		return nil, d.err
	}
	conn := &stubConn{fs: d.fs, engine: d.engine, done: make(chan error, 1)}
	d.conns = append(d.conns, conn)
	return conn, nil
}

// loadedModel builds a connected model over the fake adapters and settles its
// listings, so a test can treat both panes as loaded.
func loadedModel(t *testing.T, engine transfer.Engine) Model {
	t.Helper()
	model, _ := loadedModelWithDialer(t, &stubDialer{fs: fakefs.NewRemote(), engine: engine})
	return model
}

func loadedModelOver(t *testing.T, local, remote vfs.FS, engine transfer.Engine) Model {
	t.Helper()
	model, _ := connectModel(t, local, &stubDialer{fs: remote, engine: engine})
	return model
}

func loadedModelWithDialer(t *testing.T, dialer *stubDialer) (Model, *stubDialer) {
	t.Helper()
	return connectModel(t, localfs.New(), dialer)
}

// connectModel wires a live connection into a model without going through
// applyConnected.
//
// applyConnected returns the transfer event pump and the connection watcher,
// and neither ever returns on its own. settle abandons a parked command but
// cannot stop the goroutine running it, and a parked pump goes on reading the
// engine's channel — stealing events from any test that owns that stream. So
// the connection is wired in directly here. The real connect path is covered
// by TestInitLoadsLocalAndDialsTheFirstTarget, and disconnection by feeding
// disconnectedMsg in by hand.
func connectModel(t *testing.T, local vfs.FS, dialer *stubDialer) (Model, *stubDialer) {
	t.Helper()
	model := NewModel(local, dialer, []session.Target{testTarget}, config.Default(), nil, nil, "")
	model.width, model.height = 120, 36
	model = settle(t, model, listCmd(model.localFS, paneLocal, model.local.requestToken, model.local.path, model.local.showHidden, listingNavigate))
	if dialer.err != nil {
		return model, dialer
	}

	conn, err := dialer.Dial(context.Background(), testTarget, session.Credentials{})
	if err != nil {
		t.Fatalf("stub dial: %v", err)
	}
	model.target = testTarget
	model.conn = conn
	model.remoteFS = conn.FS()
	model.engine = conn.Engine()
	model.state = connConnected
	model = settle(t, model, model.requestListing(paneRemote, testTarget.Home(), listingNavigate))
	if !model.connected() {
		t.Fatalf("test model did not connect: state=%v err=%v", model.state, model.connErr)
	}
	return model, dialer
}

// settleGrace is how long settle waits for one command before treating it as
// parked. The fakes answer instantly, so anything slower is the transfer event
// pump or the connection watcher, which by design never return on their own.
const settleGrace = 50 * time.Millisecond

// settle runs cmd and everything it produces against the model until nothing
// is left, so tests can treat asynchronous work as if it were synchronous.
// Commands that park are skipped; tests drive those paths by hand.
func settle(t *testing.T, model Model, cmd tea.Cmd) Model {
	t.Helper()
	queue := []tea.Cmd{cmd}
	for steps := 0; len(queue) > 0; steps++ {
		if steps > 200 {
			t.Fatalf("commands never settled")
		}
		next := queue[0]
		queue = queue[1:]
		if next == nil {
			continue
		}
		result := make(chan tea.Msg, 1)
		go func() { result <- next() }()

		var msg tea.Msg
		select {
		case msg = <-result:
		case <-time.After(settleGrace):
			continue
		}

		switch typed := msg.(type) {
		case nil:
		case tea.BatchMsg:
			queue = append(queue, typed...)
		default:
			updated, follow := model.Update(msg)
			model = updated.(Model)
			queue = append(queue, follow)
		}
	}
	return model
}

// press sends one key and settles whatever it kicks off.
func press(t *testing.T, model Model, key tea.KeyMsg) Model {
	t.Helper()
	updated, cmd := model.updateKey(key)
	return settle(t, updated.(Model), cmd)
}

func runes(value string) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(value)}
}

// scriptedEngine is a transfer.Engine the tests drive by hand: nothing runs on
// a timer and no goroutine is involved, so UI tests assert on engine traffic
// without depending on scheduling. faketransfer has its own tests for the
// simulated timing behaviour.
type scriptedEngine struct {
	events   chan transfer.Event
	started  []transfer.Request
	canceled []int
	closed   bool
}

func newScriptedEngine() *scriptedEngine {
	return &scriptedEngine{events: make(chan transfer.Event, 64)}
}

func (e *scriptedEngine) Start(req transfer.Request)    { e.started = append(e.started, req) }
func (e *scriptedEngine) Cancel(id int)                 { e.canceled = append(e.canceled, id) }
func (e *scriptedEngine) Events() <-chan transfer.Event { return e.events }
func (e *scriptedEngine) Close() error                  { e.closed = true; return nil }

func (e *scriptedEngine) startedIDs() []int {
	ids := make([]int, 0, len(e.started))
	for _, req := range e.started {
		ids = append(ids, req.ID)
	}
	return ids
}

func TestShiftArrowsResizeLayout(t *testing.T) {
	model := loadedModel(t, newScriptedEngine())
	startFile := model.fileSplit.Value()
	updated, _ := model.updateKey(tea.KeyMsg{Type: tea.KeyShiftRight})
	model = updated.(Model)
	if model.fileSplit.Value() <= startFile {
		t.Fatalf("shift+right did not grow file split: got %v want > %v", model.fileSplit.Value(), startFile)
	}
	startBottom := model.bottomSplit.Value()
	updated, _ = model.updateKey(tea.KeyMsg{Type: tea.KeyShiftUp})
	model = updated.(Model)
	if model.bottomSplit.Value() <= startBottom {
		t.Fatalf("shift+up did not grow bottom split: got %v want > %v", model.bottomSplit.Value(), startBottom)
	}
}

func TestNewModelAppliesConfig(t *testing.T) {
	cfg := config.Default()
	cfg.Theme = "nord"
	cfg.Density = "comfortable"
	cfg.Shadow = false
	cfg.ShowIcons = false
	cfg.MaxParallel = 4
	cfg.Layout = config.Layout{FileSplit: 0.6, BottomSplit: 0.4}

	dialer := &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()}
	model := NewModel(localfs.New(), dialer, []session.Target{testTarget}, cfg, nil, nil, "")

	if model.theme.Name != "nord" {
		t.Fatalf("theme = %q, want nord", model.theme.Name)
	}
	if model.density != tideui.Comfortable {
		t.Fatalf("density = %q, want comfortable", model.density)
	}
	if model.shadow || model.showIcons {
		t.Fatalf("shadow=%v showIcons=%v, want both false", model.shadow, model.showIcons)
	}
	if model.maxParallel != 4 {
		t.Fatalf("maxParallel = %d, want 4", model.maxParallel)
	}
	if model.fileSplit.Value() != 0.6 || model.bottomSplit.Value() != 0.4 {
		t.Fatalf("layout = %v/%v, want 0.6/0.4", model.fileSplit.Value(), model.bottomSplit.Value())
	}
}

func TestNewModelClampsLayoutOutOfRange(t *testing.T) {
	cfg := config.Default()
	cfg.Layout = config.Layout{FileSplit: 0.9, BottomSplit: 0.05}

	dialer := &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()}
	model := NewModel(localfs.New(), dialer, nil, cfg, nil, nil, "")

	if got := model.fileSplit.Value(); got != 0.75 {
		t.Fatalf("file split clamped to %v, want 0.75", got)
	}
	if got := model.bottomSplit.Value(); got != 0.15 {
		t.Fatalf("bottom split clamped to %v, want 0.15", got)
	}
}

func TestPersistWritesOnChange(t *testing.T) {
	var saved []config.Config
	save := func(c config.Config) error { saved = append(saved, c); return nil }

	dialer := &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()}
	model := NewModel(localfs.New(), dialer, nil, config.Default(), save, nil, "")
	model.width, model.height = 120, 36

	// persist runs its save through a tea.Cmd rather than inline, so the key
	// press alone is not enough to observe it — press settles whatever
	// command comes back, the same as a real run of the program would.
	model = press(t, model, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("i")})
	if len(saved) != 1 {
		t.Fatalf("icon toggle saved %d times, want 1", len(saved))
	}
	if saved[0].ShowIcons {
		t.Fatalf("after toggling icons off, saved ShowIcons = true, want false")
	}

	before := model.fileSplit.Value()
	model = press(t, model, tea.KeyMsg{Type: tea.KeyShiftRight})
	if len(saved) != 2 {
		t.Fatalf("resize saved %d times, want 2", len(saved))
	}
	if saved[1].Layout.FileSplit <= before {
		t.Fatalf("after widening, saved FileSplit = %v, want > %v", saved[1].Layout.FileSplit, before)
	}
}

func TestThemePickerIncludesTideNight(t *testing.T) {
	themes := appThemes()
	if len(themes) == 0 || themes[0].Name != "tide-night" {
		t.Fatalf("first theme = %q, want tide-night", themes[0].Name)
	}
}

func TestBottomPaneScrolls(t *testing.T) {
	model := loadedModel(t, newScriptedEngine())
	model.width, model.height = 100, 30
	model.focus = focusQueue
	for i := 0; i < 40; i++ {
		model.transfers = append(model.transfers, domain.Transfer{ID: i, Status: domain.Queued})
	}
	visible := model.bottomVisibleRows()
	if visible <= 0 || visible >= len(model.transfers) {
		t.Fatalf("expected a visible row count smaller than the transfer count, got %d visible of %d", visible, len(model.transfers))
	}

	// One down moves the row cursor; the offset does not move yet, since the
	// cursor is still inside the visible window.
	updated, _ := model.updateKey(tea.KeyMsg{Type: tea.KeyDown})
	model = updated.(Model)
	if model.bottomCursor != 1 {
		t.Fatalf("bottomCursor after one down = %d, want 1", model.bottomCursor)
	}
	if model.bottomOffset != 0 {
		t.Fatalf("bottomOffset after one down = %d, want 0 (cursor still inside the visible window)", model.bottomOffset)
	}

	for i := 0; i < 100; i++ {
		updated, _ = model.updateKey(tea.KeyMsg{Type: tea.KeyDown})
		model = updated.(Model)
	}
	if wantCursor := len(model.transfers) - 1; model.bottomCursor != wantCursor {
		t.Fatalf("bottomCursor after many downs = %d, want clamped to %d", model.bottomCursor, wantCursor)
	}
	if wantOffset := len(model.transfers) - visible; model.bottomOffset != wantOffset {
		t.Fatalf("bottomOffset after many downs = %d, want clamped to %d", model.bottomOffset, wantOffset)
	}

	updated, _ = model.updateKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("1")})
	model = updated.(Model)
	if model.bottomOffset != 0 || model.bottomCursor != 0 {
		t.Fatalf("switching tabs should reset bottomOffset and bottomCursor, got offset=%d cursor=%d", model.bottomOffset, model.bottomCursor)
	}
}

func TestLogTabOpensScrolledToLatest(t *testing.T) {
	model := loadedModel(t, newScriptedEngine())
	model.width, model.height = 100, 30
	model.focus = focusQueue
	for i := 0; i < 50; i++ {
		model.logs = append(model.logs, "line")
	}

	updated, _ := model.updateKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("4")})
	model = updated.(Model)
	want := len(model.logs) - model.bottomVisibleRows()
	if model.bottomOffset != want {
		t.Fatalf("log tab bottomOffset = %d, want %d (scrolled to latest)", model.bottomOffset, want)
	}
}

func TestBottomPaneAutoFollowsWhenAlreadyAtBottom(t *testing.T) {
	model := loadedModel(t, newScriptedEngine())
	model.width, model.height = 100, 30
	model.local.entries = []domain.Entry{{Name: "a"}}
	model.local.cursor = 0
	model.focus = focusQueue
	model.bottomTab = tabQueue
	for i := 0; i < 30; i++ {
		model.transfers = append(model.transfers, domain.Transfer{ID: i, Status: domain.Queued})
	}
	for i := 0; i < 100; i++ {
		updated, _ := model.updateKey(tea.KeyMsg{Type: tea.KeyDown})
		model = updated.(Model)
	}
	if !model.isAtBottomPane() {
		t.Fatalf("expected to be scrolled to the bottom before new activity arrives")
	}

	// "u" starts a preflight scan; queuing lands asynchronously once it
	// settles, via preflightScanMsg's own wasAtBottom/settleBottomOffset
	// handling (model.go), exactly like real usage (a transferTick or
	// queued transfer growing the list mid-session).
	model = press(t, model, runes("u"))
	if len(model.transfers) != 31 {
		t.Fatalf("expected queueUpload to add exactly one transfer, got %d total", len(model.transfers))
	}

	wantOffset := len(model.transfers) - model.bottomVisibleRows()
	if model.bottomOffset != wantOffset {
		t.Fatalf("bottomOffset after queuing a transfer while at bottom = %d, want %d (auto-follow)", model.bottomOffset, wantOffset)
	}
}

func TestBottomPaneStaysPutWhenScrolledUpDuringActivity(t *testing.T) {
	model := loadedModel(t, newScriptedEngine())
	model.width, model.height = 100, 30
	model.focus = focusQueue
	for i := 0; i < 30; i++ {
		model.transfers = append(model.transfers, domain.Transfer{ID: i, Status: domain.Queued})
	}
	visible := model.bottomVisibleRows()

	// Push the cursor exactly one row past the visible window, so the
	// offset advances by exactly one -- scrolled, but nowhere near the end.
	for i := 0; i < visible; i++ {
		updated, _ := model.updateKey(tea.KeyMsg{Type: tea.KeyDown})
		model = updated.(Model)
	}
	if model.bottomOffset != 1 {
		t.Fatalf("bottomOffset after scrolling one row past the visible window = %d, want 1", model.bottomOffset)
	}
	if model.isAtBottomPane() {
		t.Fatalf("expected to not be at the bottom after scrolling only one row into a long list")
	}

	next, _ := model.Update(transfer.Event{ID: 5, Kind: transfer.Progress, BytesDone: 10})
	model = next.(Model)
	if model.bottomOffset != 1 {
		t.Fatalf("bottomOffset after engine activity while scrolled up = %d, want unchanged at 1", model.bottomOffset)
	}
}

func TestManualScrollUpIsNotOverriddenByFollow(t *testing.T) {
	model := loadedModel(t, newScriptedEngine())
	model.width, model.height = 100, 30
	model.focus = focusQueue
	for i := 0; i < 30; i++ {
		model.transfers = append(model.transfers, domain.Transfer{ID: i, Status: domain.Queued})
	}
	for i := 0; i < 100; i++ {
		updated, _ := model.updateKey(tea.KeyMsg{Type: tea.KeyDown})
		model = updated.(Model)
	}
	atBottom := model.bottomCursor

	updated, _ := model.updateKey(tea.KeyMsg{Type: tea.KeyUp})
	model = updated.(Model)
	if model.bottomCursor != atBottom-1 {
		t.Fatalf("scrolling up from the bottom = %d, want %d (not snapped back by auto-follow)", model.bottomCursor, atBottom-1)
	}
}

func TestIconsToggleAndAsciiFallback(t *testing.T) {
	model := loadedModel(t, newScriptedEngine())
	if !model.showIcons {
		t.Fatalf("icons should default on")
	}

	updated, _ := model.updateKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("i")})
	model = updated.(Model)
	if model.showIcons {
		t.Fatalf("pressing i should turn icons off")
	}
	renderer := tideui.NewRenderer(model.theme, tideui.StyleOptions{})
	if got := model.entryIcon(renderer, domain.Entry{Kind: domain.EntryDir}); got != ">" {
		t.Fatalf("dir icon with icons off = %q, want ascii fallback %q", got, ">")
	}

	updated, _ = model.updateKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("i")})
	model = updated.(Model)
	if !model.showIcons {
		t.Fatalf("pressing i again should turn icons back on")
	}
	renderer = tideui.NewRenderer(model.theme, tideui.StyleOptions{})
	if got := model.entryIcon(renderer, domain.Entry{Kind: domain.EntryDir}); got != "▸" {
		t.Fatalf("dir icon with icons on = %q, want unicode glyph", got)
	}

	// An ASCII-presentation theme (vt52) should fall back to ASCII glyphs
	// even when the icon toggle itself is on.
	model.theme = tideui.VT52
	renderer = tideui.NewRenderer(model.theme, tideui.StyleOptions{})
	if got := model.entryIcon(renderer, domain.Entry{Kind: domain.EntryDir}); got != ">" {
		t.Fatalf("dir icon under an ASCII theme = %q, want ascii fallback %q", got, ">")
	}
}

func TestViewContainsThreeOperationalRegions(t *testing.T) {
	model := loadedModel(t, newScriptedEngine())
	model.width = 120
	model.height = 36
	view := model.View()
	for _, want := range []string{"Local", "Remote", "Transfers", "Queue", "Failed", "History", "Log", "Stats"} {
		if !strings.Contains(view, want) {
			t.Fatalf("view missing %q\n%s", want, view)
		}
	}
}

func TestMouseClickSelectsTheClickedRow(t *testing.T) {
	model := loadedModel(t, newScriptedEngine())
	model.width, model.height = 120, 36
	model.local.entries = []domain.Entry{{Name: "a"}, {Name: "b"}, {Name: "c"}, {Name: "d"}}
	model.local.cursor, model.local.offset = 0, 0

	click := func(y int) Model {
		next, _ := model.updateMouse(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonLeft, X: 5, Y: y})
		return next.(Model)
	}

	// firstFileRow is the first entry; anything above it is chrome and must
	// not move the cursor.
	got := click(firstFileRow)
	if got.focus != focusLocal || got.local.cursor != 0 {
		t.Fatalf("click on the first entry row: focus=%v cursor=%d, want local pane cursor 0", got.focus, got.local.cursor)
	}
	if got := click(firstFileRow + 2); got.local.cursor != 2 {
		t.Fatalf("click two rows down = cursor %d, want 2", got.local.cursor)
	}

	model.local.cursor = 3
	if got := click(firstFileRow - 1); got.local.cursor != 3 {
		t.Fatalf("click on the column header moved the cursor to %d, want it left at 3", got.local.cursor)
	}
}

func TestMouseClickBelowTopPaneFocusesQueue(t *testing.T) {
	model := loadedModel(t, newScriptedEngine())
	model.width, model.height = 120, 36
	// The row right after the top panes belongs to the transfers pane, using
	// the same height View draws with.
	next, _ := model.updateMouse(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonLeft, X: 5, Y: 1 + model.topPaneHeight()})
	if got := next.(Model).focus; got != focusQueue {
		t.Fatalf("click below the top panes focused %v, want focusQueue", got)
	}
}

func TestEnteringDirectoryClearsSelection(t *testing.T) {
	model := loadedModel(t, newScriptedEngine())
	model.focus = focusRemote
	model = settle(t, model, model.navigateTo(paneRemote, "/"))

	// Select every entry in the root, then walk into a subdirectory.
	model = press(t, model, tea.KeyMsg{Type: tea.KeyCtrlA})
	if len(model.remote.selected) == 0 {
		t.Fatalf("expected ctrl+a to select the root entries")
	}
	for index, entry := range model.remote.entries {
		if entry.IsDir() {
			model.remote.cursor = index
			break
		}
	}
	model = press(t, model, tea.KeyMsg{Type: tea.KeyEnter})

	if model.remote.path == "/" {
		t.Fatalf("enter did not move into a subdirectory")
	}
	if len(model.remote.selected) != 0 {
		t.Fatalf("selection survived a directory change: %v", model.remote.selected)
	}
	if model.remote.cursor != 1 || model.remote.offset != 0 {
		t.Fatalf("entering a directory left cursor=%d offset=%d, want 1/0", model.remote.cursor, model.remote.offset)
	}

	// Going back up is a directory change too.
	model.remote.selected["public_html"] = true
	model = press(t, model, tea.KeyMsg{Type: tea.KeyBackspace})
	if model.remote.path != "/" {
		t.Fatalf("backspace left the pane at %q, want /", model.remote.path)
	}
	if len(model.remote.selected) != 0 {
		t.Fatalf("selection survived a move to the parent directory: %v", model.remote.selected)
	}
}

func TestFilePaneScrollsWithTheVisibleHeight(t *testing.T) {
	model := loadedModel(t, newScriptedEngine())
	model.width, model.height = 120, 36
	model.focus = focusLocal
	entries := make([]domain.Entry, 60)
	for i := range entries {
		entries[i] = domain.Entry{Name: string(rune('a' + i%26))}
	}
	model.local.entries = entries
	model.local.cursor, model.local.offset = 0, 0

	visible := model.filePaneVisibleRows()
	if visible <= 0 || visible >= len(entries) {
		t.Fatalf("visible rows = %d, want a window smaller than the %d entries", visible, len(entries))
	}

	// Walking to the last row the window can show must not scroll yet.
	for i := 0; i < visible-1; i++ {
		updated, _ := model.updateKey(tea.KeyMsg{Type: tea.KeyDown})
		model = updated.(Model)
	}
	if model.local.offset != 0 {
		t.Fatalf("offset = %d before the cursor leaves the window, want 0", model.local.offset)
	}

	// One more step scrolls by exactly one row.
	updated, _ := model.updateKey(tea.KeyMsg{Type: tea.KeyDown})
	model = updated.(Model)
	if model.local.offset != 1 {
		t.Fatalf("offset after the cursor leaves the window = %d, want 1", model.local.offset)
	}

	// The cursor must stay inside the drawn window at every point.
	for i := 0; i < len(entries)+10; i++ {
		updated, _ := model.updateKey(tea.KeyMsg{Type: tea.KeyDown})
		model = updated.(Model)
		if model.local.cursor < model.local.offset || model.local.cursor >= model.local.offset+visible {
			t.Fatalf("cursor %d outside the window [%d,%d)", model.local.cursor, model.local.offset, model.local.offset+visible)
		}
	}
	if want := len(entries) - visible; model.local.offset != want {
		t.Fatalf("offset at the end of the list = %d, want %d", model.local.offset, want)
	}
}

func TestParallelismIsCappedByMaxParallel(t *testing.T) {
	engine := newScriptedEngine()
	model := loadedModel(t, engine)
	model.maxParallel = 3
	for i := 0; i < 10; i++ {
		model.transfers = append(model.transfers, domain.Transfer{ID: i + 1, BytesTotal: 10_000_000, Status: domain.Queued})
	}
	model.startQueuedTransfers()

	if got := countStatus(model.transfers, domain.Active); got != 3 {
		t.Fatalf("active transfers = %d, want maxParallel of 3", got)
	}
	if got := engine.startedIDs(); len(got) != 3 {
		t.Fatalf("engine started %v, want exactly 3 requests", got)
	}
}

func TestQueuingHandsTheRequestToTheEngine(t *testing.T) {
	engine := newScriptedEngine()
	model := loadedModel(t, engine)
	model.focus = focusLocal
	model.local.path = "/tmp"
	model.remote.path = "/public_html"
	model.local.entries = []domain.Entry{{Name: "report.pdf", Size: 500_000}}
	model.local.cursor = 0

	model = press(t, model, runes("u"))

	if len(engine.started) != 1 {
		t.Fatalf("engine received %d requests, want 1", len(engine.started))
	}
	req := engine.started[0]
	if req.Source != "/tmp/report.pdf" || req.Destination != "/public_html/report.pdf" {
		t.Fatalf("request paths = %q -> %q", req.Source, req.Destination)
	}
	if req.Size != 500_000 || req.Direction != domain.Upload {
		t.Fatalf("request size/direction = %d/%v, want 500000/Upload", req.Size, req.Direction)
	}
	if got := model.transfers[0].Status; got != domain.Active {
		t.Fatalf("queued transfer status = %v, want Active once handed to the engine", got)
	}
}

func TestEngineEventsDriveTransferState(t *testing.T) {
	engine := newScriptedEngine()
	model := loadedModel(t, engine)
	model.width, model.height = 100, 30
	model.transfers = []domain.Transfer{
		{ID: 1, BytesTotal: 1000, Status: domain.Queued},
		{ID: 2, BytesTotal: 1000, Status: domain.Queued},
	}

	apply := func(event transfer.Event) {
		next, _ := model.Update(event)
		model = next.(Model)
	}

	apply(transfer.Event{ID: 1, Kind: transfer.Progress, BytesDone: 400})
	if got := model.transfers[0]; got.Status != domain.Active || got.BytesDone != 400 {
		t.Fatalf("after progress: status=%v bytes=%d, want Active/400", got.Status, got.BytesDone)
	}

	apply(transfer.Event{ID: 1, Kind: transfer.Completed, BytesDone: 1000})
	if got := model.transfers[0]; got.Status != domain.Done || got.BytesDone != got.BytesTotal {
		t.Fatalf("after completion: status=%v bytes=%d, want Done/1000", got.Status, got.BytesDone)
	}

	apply(transfer.Event{ID: 2, Kind: transfer.Failed, BytesDone: 600, Err: errors.New("connection reset by peer")})
	failed := model.transfers[1]
	if failed.Status != domain.Failed {
		t.Fatalf("after failure: status=%v, want Failed", failed.Status)
	}
	if failed.Message != "connection reset by peer" {
		t.Fatalf("failure message = %q, want the engine's error", failed.Message)
	}

	model.bottomTab = tabFailed
	if got := model.bottomRowCount(); got != 1 {
		t.Fatalf("failed tab row count = %d, want 1", got)
	}
	if view := model.View(); !strings.Contains(view, "connection reset by peer") {
		t.Fatalf("failed tab should render the engine's message\n%s", view)
	}

	// An event for a transfer the UI does not know about must be ignored.
	apply(transfer.Event{ID: 999, Kind: transfer.Completed, BytesDone: 1})
	if len(model.transfers) != 2 {
		t.Fatalf("an unknown event changed the queue: %d rows", len(model.transfers))
	}
}

func TestProgressWithAnUnknownTotalStillTracksBytesDone(t *testing.T) {
	model := loadedModel(t, newScriptedEngine())
	// BytesTotal 0 stands in for a listing that could not report a real
	// size (an FTP LIST parser that gave up, say).
	model.transfers = []domain.Transfer{{ID: 1, BytesTotal: 0, Status: domain.Queued}}

	next, _ := model.Update(transfer.Event{ID: 1, Kind: transfer.Progress, BytesDone: 500})
	model = next.(Model)
	if got := model.transfers[0].BytesDone; got != 500 {
		t.Fatalf("BytesDone = %d after progress with an unknown total, want 500 (not clamped to the 0 total)", got)
	}

	next, _ = model.Update(transfer.Event{ID: 1, Kind: transfer.Completed, BytesDone: 1500})
	model = next.(Model)
	if got := model.transfers[0].BytesDone; got != 1500 {
		t.Fatalf("BytesDone = %d after completion with an unknown total, want the engine's real count of 1500", got)
	}
}

func TestFinishedTransferFreesASlotForTheNextOne(t *testing.T) {
	engine := newScriptedEngine()
	model := loadedModel(t, engine)
	model.maxParallel = 2
	model.transfers = []domain.Transfer{
		{ID: 1, BytesTotal: 1000, Status: domain.Queued},
		{ID: 2, BytesTotal: 1000, Status: domain.Queued},
		{ID: 3, BytesTotal: 1000, Status: domain.Queued},
	}
	model.startQueuedTransfers()
	if got := engine.startedIDs(); len(got) != 2 {
		t.Fatalf("engine started %v, want the first 2 only", got)
	}

	next, _ := model.Update(transfer.Event{ID: 1, Kind: transfer.Completed, BytesDone: 1000})
	model = next.(Model)

	if got := engine.startedIDs(); len(got) != 3 || got[2] != 3 {
		t.Fatalf("engine started %v, want transfer 3 to take the freed slot", got)
	}
	if got := countStatus(model.transfers, domain.Active); got != 2 {
		t.Fatalf("active transfers = %d, want the cap to stay at 2", got)
	}
}

func TestCancelStopsActiveTransfers(t *testing.T) {
	engine := newScriptedEngine()
	model := loadedModel(t, engine)
	model.transfers = []domain.Transfer{
		{ID: 1, BytesTotal: 1000, Status: domain.Active},
		{ID: 2, BytesTotal: 1000, Status: domain.Queued},
	}

	updated, _ := model.updateKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")})
	model = updated.(Model)
	if len(engine.canceled) != 1 || engine.canceled[0] != 1 {
		t.Fatalf("engine.Cancel calls = %v, want just the active transfer 1", engine.canceled)
	}

	// The row does not change until the engine confirms.
	if got := model.transfers[0].Status; got != domain.Active {
		t.Fatalf("status right after requesting cancel = %v, want still Active", got)
	}
	next, _ := model.Update(transfer.Event{ID: 1, Kind: transfer.Canceled, BytesDone: 400})
	model = next.(Model)
	if got := model.transfers[0]; got.Status != domain.Canceled || got.Message != "canceled" {
		t.Fatalf("after the cancel event: status=%v message=%q, want Canceled/canceled", got.Status, got.Message)
	}
	// Canceled shares the Failed tab — there is no tab of its own.
	model.bottomTab = tabFailed
	if got := model.bottomRowCount(); got != 1 {
		t.Fatalf("failed tab row count = %d, want the canceled transfer counted in it", got)
	}
}

func TestQuitSchedulesAConnectionShutdown(t *testing.T) {
	model, dialer := loadedModelWithDialer(t, &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()})

	_, cmd := model.updateKey(runes("q"))
	if cmd == nil {
		t.Fatalf("quit produced no command, so nothing shuts the connection down")
	}
	// tea.Sequence hands its commands to the runtime rather than running them,
	// so the sequence itself cannot be executed here. Check the shutdown
	// command it carries does close the connection.
	if msg := closeConnCmd(model.conn)(); msg != nil {
		t.Fatalf("closeConnCmd returned %v, want no message", msg)
	}
	if !dialer.conns[0].closed {
		t.Fatalf("quitting did not close the connection")
	}
}

func TestClosedEventStreamStopsThePump(t *testing.T) {
	engine := newScriptedEngine()
	model := loadedModel(t, engine)
	close(engine.events)

	msg := waitForTransferEvent(engine.Events())()
	if _, ok := msg.(transferStreamClosed); !ok {
		t.Fatalf("a closed event channel produced %T, want transferStreamClosed", msg)
	}
	if _, cmd := model.Update(transferStreamClosed{}); cmd != nil {
		t.Fatalf("the UI should stop pumping once the stream is closed")
	}
}

func TestInitLoadsLocalAndDialsTheFirstTarget(t *testing.T) {
	dialer := &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()}
	model := NewModel(localfs.New(), dialer, []session.Target{testTarget}, config.Default(), nil, nil, "")
	model.width, model.height = 120, 36

	if !model.local.loading {
		t.Fatalf("the local pane should start in its loading state")
	}
	if model.state != connConnecting {
		t.Fatalf("state = %v before Init, want connecting", model.state)
	}
	if model.connected() {
		t.Fatalf("a constructor cannot dial; the model must not report connected")
	}

	model = settle(t, model, model.Init())

	if model.local.loading || len(model.local.entries) == 0 {
		t.Fatalf("local pane did not load: loading=%v entries=%d", model.local.loading, len(model.local.entries))
	}
	if len(dialer.calls) != 1 || !dialer.calls[0].SameConnection(testTarget) {
		t.Fatalf("dialer calls = %v, want one for the first target", dialer.calls)
	}
	if !model.connected() {
		t.Fatalf("state = %v after Init, want connected", model.state)
	}
	// The remote pane opens on the target's start path, not on whatever the
	// previous connection was showing.
	if model.remote.path != testTarget.StartPath {
		t.Fatalf("remote pane opened at %q, want the target's start path %q", model.remote.path, testTarget.StartPath)
	}
	if len(model.remote.entries) == 0 {
		t.Fatalf("remote pane has no entries after connecting")
	}
}

func TestModelWithNoTargetsStartsDisconnected(t *testing.T) {
	dialer := &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()}
	model := NewModel(localfs.New(), dialer, nil, config.Default(), nil, nil, "")
	model.width, model.height = 120, 36
	model = settle(t, model, model.Init())

	if model.state != connDisconnected || model.connected() {
		t.Fatalf("state = %v, want disconnected", model.state)
	}
	if len(dialer.calls) != 0 {
		t.Fatalf("dialed %v with no targets configured", dialer.calls)
	}
	if len(model.local.entries) == 0 {
		t.Fatalf("the local pane must work while disconnected")
	}
}

func TestLocalPaneShowsParentDirectoryRow(t *testing.T) {
	local := fakefs.NewRemote()
	model := loadedModelOver(t, local, fakefs.NewRemote(), newScriptedEngine())
	model = settle(t, model, model.navigateTo(paneLocal, "/public_html"))

	if len(model.local.entries) == 0 || model.local.entries[0].Name != parentEntryName {
		t.Fatalf("local entries = %+v, want parent row first", model.local.entries)
	}
}

func TestLocalPaneParentDirectoryRowNavigatesUp(t *testing.T) {
	local := fakefs.NewRemote()
	model := loadedModelOver(t, local, fakefs.NewRemote(), newScriptedEngine())
	model = settle(t, model, model.navigateTo(paneLocal, "/public_html"))
	model.focus = focusLocal
	model.local.cursor = 0

	model = press(t, model, tea.KeyMsg{Type: tea.KeyEnter})

	if model.local.path != "/" {
		t.Fatalf("local path = %q, want parent /", model.local.path)
	}
	if len(model.local.entries) > 0 && model.local.entries[0].Name == parentEntryName {
		t.Fatalf("root local pane should not show a parent row")
	}
}

func TestLocalPaneParentDirectoryRowIsNotSelectable(t *testing.T) {
	local := fakefs.NewRemote()
	model := loadedModelOver(t, local, fakefs.NewRemote(), newScriptedEngine())
	model = settle(t, model, model.navigateTo(paneLocal, "/public_html"))
	model.focus = focusLocal
	model.local.cursor = 0

	model = press(t, model, tea.KeyMsg{Type: tea.KeySpace})
	if model.local.selected[parentEntryName] {
		t.Fatalf("parent row should not be selectable: %v", model.local.selected)
	}

	model = press(t, model, tea.KeyMsg{Type: tea.KeyCtrlA})
	if model.local.selected[parentEntryName] {
		t.Fatalf("select all should skip parent row: %v", model.local.selected)
	}
}

func TestFileActionCreatesFolderInFocusedPane(t *testing.T) {
	local := fakefs.NewRemote()
	model := loadedModelOver(t, local, fakefs.NewRemote(), newScriptedEngine())
	model.focus = focusLocal
	model.local.path = "/public_html"

	model = press(t, model, runes("n"))
	model = press(t, model, runes("drafts"))
	model = press(t, model, tea.KeyMsg{Type: tea.KeyEnter})

	if model.overlay != overlayNone {
		t.Fatalf("overlay = %v after mkdir, want none", model.overlay)
	}
	found := false
	for _, entry := range model.local.entries {
		if entry.Name == "drafts" && entry.IsDir() {
			found = true
		}
	}
	if !found {
		t.Fatalf("local entries after mkdir = %+v, want drafts directory", model.local.entries)
	}
}

// typeKeys presses each rune as its own KeyMsg, the way a real terminal
// delivers typing (runes("...") sends one batched message and hides key
// handlers that special-case single letters).
func typeKeys(t *testing.T, model Model, text string) Model {
	t.Helper()
	for _, r := range text {
		model = press(t, model, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	return model
}

func TestFileActionNamePromptAcceptsReservedLetters(t *testing.T) {
	local := fakefs.NewRemote()
	model := loadedModelOver(t, local, fakefs.NewRemote(), newScriptedEngine())
	model = settle(t, model, model.navigateTo(paneLocal, "/public_html"))
	model.focus = focusLocal

	model = press(t, model, runes("n"))
	model = typeKeys(t, model, "notes-query") // n, q and y all land in the name

	if model.overlay != overlayFileAction || model.fileAction == nil {
		t.Fatalf("prompt was dismissed while typing; overlay=%v", model.overlay)
	}
	if model.fileAction.text != "notes-query" {
		t.Fatalf("fileAction.text = %q, want \"notes-query\"", model.fileAction.text)
	}

	model = press(t, model, tea.KeyMsg{Type: tea.KeyEnter})
	found := false
	for _, entry := range model.local.entries {
		if entry.Name == "notes-query" && entry.IsDir() {
			found = true
		}
	}
	if !found {
		t.Fatalf("entries after mkdir = %+v, want notes-query directory", model.local.entries)
	}
}

func TestFileActionRejectsNameWithPathSeparator(t *testing.T) {
	local := fakefs.NewRemote()
	model := loadedModelOver(t, local, fakefs.NewRemote(), newScriptedEngine())
	model = settle(t, model, model.navigateTo(paneLocal, "/public_html"))
	model.focus = focusLocal

	model = press(t, model, runes("n"))
	model = typeKeys(t, model, "../escape")
	model = press(t, model, tea.KeyMsg{Type: tea.KeyEnter})

	if model.overlay != overlayFileAction {
		t.Fatalf("overlay = %v, want prompt to stay open on invalid name", model.overlay)
	}
	if _, err := local.List(context.Background(), "/escape", false); err == nil {
		t.Fatalf("mkdir created a directory outside the pane path")
	}
}

func TestFileActionRenamesHighlightedItem(t *testing.T) {
	local := fakefs.NewRemote()
	model := loadedModelOver(t, local, fakefs.NewRemote(), newScriptedEngine())
	model = settle(t, model, model.navigateTo(paneLocal, "/public_html"))
	model.focus = focusLocal
	for i, entry := range model.local.entries {
		if entry.Name == "robots.txt" {
			model.local.cursor = i
		}
	}

	model = press(t, model, tea.KeyMsg{Type: tea.KeyF2})
	model = press(t, model, tea.KeyMsg{Type: tea.KeyCtrlU})
	model = press(t, model, runes("humans.txt"))
	model = press(t, model, tea.KeyMsg{Type: tea.KeyEnter})

	found := false
	for _, entry := range model.local.entries {
		if entry.Name == "humans.txt" {
			found = true
		}
		if entry.Name == "robots.txt" {
			t.Fatalf("old name still present after rename: %+v", model.local.entries)
		}
	}
	if !found {
		t.Fatalf("local entries after rename = %+v, want humans.txt", model.local.entries)
	}
}

func TestFileActionRenameOntoExistingNameConfirmsThenOverwrites(t *testing.T) {
	local := fakefs.NewRemote()
	model := loadedModelOver(t, local, fakefs.NewRemote(), newScriptedEngine())
	model = settle(t, model, model.navigateTo(paneLocal, "/public_html"))
	model.focus = focusLocal
	for i, entry := range model.local.entries {
		if entry.Name == "robots.txt" {
			model.local.cursor = i
		}
	}

	model = press(t, model, tea.KeyMsg{Type: tea.KeyF2})
	model = press(t, model, tea.KeyMsg{Type: tea.KeyCtrlU})
	model = press(t, model, runes("app.css")) // app.css already exists in /public_html
	model = press(t, model, tea.KeyMsg{Type: tea.KeyEnter})

	if model.overlay != overlayFileAction || model.fileAction == nil || model.fileAction.kind != fileActionRenameForce {
		t.Fatalf("overlay=%v fileAction=%+v, want a replace confirmation", model.overlay, model.fileAction)
	}

	model = press(t, model, runes("y"))

	if model.overlay != overlayNone {
		t.Fatalf("overlay = %v after confirming replace, want none", model.overlay)
	}
	appCSS := 0
	for _, entry := range model.local.entries {
		switch entry.Name {
		case "robots.txt":
			t.Fatalf("source name still present after replace: %+v", model.local.entries)
		case "app.css":
			appCSS++
		}
	}
	if appCSS != 1 {
		t.Fatalf("app.css appears %d times after replace, want exactly 1", appCSS)
	}
}

func TestFileActionRenameOntoExistingNameCanBeCancelled(t *testing.T) {
	local := fakefs.NewRemote()
	model := loadedModelOver(t, local, fakefs.NewRemote(), newScriptedEngine())
	model = settle(t, model, model.navigateTo(paneLocal, "/public_html"))
	model.focus = focusLocal
	for i, entry := range model.local.entries {
		if entry.Name == "robots.txt" {
			model.local.cursor = i
		}
	}

	model = press(t, model, tea.KeyMsg{Type: tea.KeyF2})
	model = press(t, model, tea.KeyMsg{Type: tea.KeyCtrlU})
	model = press(t, model, runes("app.css"))
	model = press(t, model, tea.KeyMsg{Type: tea.KeyEnter})
	model = press(t, model, tea.KeyMsg{Type: tea.KeyEsc})

	if model.overlay != overlayNone {
		t.Fatalf("overlay = %v after cancelling replace, want none", model.overlay)
	}
	var sawRobots, sawApp bool
	for _, entry := range model.local.entries {
		sawRobots = sawRobots || entry.Name == "robots.txt"
		sawApp = sawApp || entry.Name == "app.css"
	}
	if !sawRobots || !sawApp {
		t.Fatalf("entries after cancel = %+v, want both robots.txt and app.css untouched", model.local.entries)
	}
}

func TestFileActionDeletesSelectedItemsAfterConfirm(t *testing.T) {
	local := fakefs.NewRemote()
	model := loadedModelOver(t, local, fakefs.NewRemote(), newScriptedEngine())
	model = settle(t, model, model.navigateTo(paneLocal, "/public_html"))
	model.focus = focusLocal
	model.local.selected = map[string]bool{"robots.txt": true}

	model = press(t, model, tea.KeyMsg{Type: tea.KeyDelete})
	if model.overlay != overlayFileAction {
		t.Fatalf("overlay = %v after delete, want file action confirmation", model.overlay)
	}
	model = press(t, model, runes("y"))

	for _, entry := range model.local.entries {
		if entry.Name == "robots.txt" {
			t.Fatalf("deleted file still present: %+v", model.local.entries)
		}
	}
}

func TestFileActionDeletesANonEmptyDirectoryAndItsContents(t *testing.T) {
	local := fakefs.NewRemote() // /public_html/assets holds three files
	model := loadedModelOver(t, local, fakefs.NewRemote(), newScriptedEngine())
	model = settle(t, model, model.navigateTo(paneLocal, "/public_html"))
	model.focus = focusLocal
	model.local.selected = map[string]bool{"assets": true}

	model = press(t, model, tea.KeyMsg{Type: tea.KeyDelete})
	if model.overlay != overlayFileAction {
		t.Fatalf("delete did not open the confirmation overlay")
	}
	model = press(t, model, runes("y"))

	if model.statusErr {
		t.Fatalf("recursive delete reported an error: %q", model.status)
	}
	for _, entry := range model.local.entries {
		if entry.Name == "assets" {
			t.Fatalf("the non-empty directory is still listed: %+v", model.local.entries)
		}
	}
	if _, err := local.List(context.Background(), "/public_html/assets", true); err == nil {
		t.Fatalf("the deleted directory still lists — its contents survived")
	}
}

func TestPaneStaysUsableWhileLoading(t *testing.T) {
	model := loadedModel(t, newScriptedEngine())
	model.focus = focusRemote
	before := append([]domain.Entry(nil), model.remote.entries...)

	cmd := model.navigateTo(paneRemote, "/releases")

	if !model.remote.loading {
		t.Fatalf("pane should be marked loading while the listing is in flight")
	}
	if model.remote.displayPath() != "/releases" {
		t.Fatalf("header shows %q while loading, want the directory being opened", model.remote.displayPath())
	}
	if model.remote.path == "/releases" {
		t.Fatalf("path must not be committed until the listing succeeds")
	}
	if len(model.remote.entries) != len(before) {
		t.Fatalf("pane contents changed before the listing landed")
	}
	if view := model.View(); !strings.Contains(view, "/releases") {
		t.Fatalf("the loading directory should appear in the pane header\n%s", view)
	}

	model = settle(t, model, cmd)

	if model.remote.loading || model.remote.path != "/releases" {
		t.Fatalf("after the listing landed: loading=%v path=%q", model.remote.loading, model.remote.path)
	}
	if model.remote.displayPath() != "/releases" {
		t.Fatalf("displayPath = %q after loading", model.remote.displayPath())
	}
}

func TestStaleListingIsIgnored(t *testing.T) {
	model := loadedModel(t, newScriptedEngine())
	model.focus = focusRemote

	// Two navigations in flight at once, as two quick Enter presses would do.
	slow := model.navigateTo(paneRemote, "/releases")
	fast := model.navigateTo(paneRemote, "/incoming")

	// The newer request answers first.
	model = settle(t, model, fast)
	if model.remote.path != "/incoming" {
		t.Fatalf("newest listing did not land: path = %q", model.remote.path)
	}
	landed := append([]domain.Entry(nil), model.remote.entries...)

	// The older reply arrives late and must be dropped.
	model = settle(t, model, slow)
	if model.remote.path != "/incoming" {
		t.Fatalf("a stale listing overwrote the newer directory: path = %q", model.remote.path)
	}
	if len(model.remote.entries) != len(landed) {
		t.Fatalf("a stale listing replaced the newer entries")
	}
	if model.remote.loading {
		t.Fatalf("a stale reply should not put the pane back into loading")
	}
}

func TestFailedListingLeavesThePaneWhereItWas(t *testing.T) {
	model := loadedModel(t, newScriptedEngine())
	model.focus = focusRemote
	model = settle(t, model, model.navigateTo(paneRemote, "/public_html"))

	pathBefore := model.remote.path
	entriesBefore := len(model.remote.entries)

	model = settle(t, model, model.navigateTo(paneRemote, "/does-not-exist"))

	if model.remote.path != pathBefore {
		t.Fatalf("a failed listing moved the pane to %q, want it left at %q", model.remote.path, pathBefore)
	}
	if len(model.remote.entries) != entriesBefore {
		t.Fatalf("a failed listing changed the pane contents")
	}
	if model.remote.loading {
		t.Fatalf("pane stuck in its loading state after a failed listing")
	}
	if !model.statusErr {
		t.Fatalf("a failed listing should report an error, status = %q", model.status)
	}
	if !strings.Contains(model.status, "remote") {
		t.Fatalf("error status = %q, want it to name the pane", model.status)
	}
}

func TestRefreshKeepsCursorAndSelection(t *testing.T) {
	model := loadedModel(t, newScriptedEngine())
	model.focus = focusRemote
	model = settle(t, model, model.navigateTo(paneRemote, "/public_html"))

	model.remote.cursor = 2
	model.remote.selected[model.remote.entries[2].Name] = true

	model = press(t, model, runes("r"))

	if model.remote.cursor != 2 {
		t.Fatalf("refresh moved the cursor to %d, want it left at 2", model.remote.cursor)
	}
	if len(model.remote.selected) != 1 {
		t.Fatalf("refresh dropped the selection: %v", model.remote.selected)
	}
	if model.remote.path != "/public_html" {
		t.Fatalf("refresh changed the directory to %q", model.remote.path)
	}
}

func TestToggleHiddenRelistsOnlyTheFocusedPane(t *testing.T) {
	model := loadedModel(t, newScriptedEngine())
	model.focus = focusRemote
	model = settle(t, model, model.navigateTo(paneRemote, "/"))

	visible := len(model.remote.entries)
	localToken := model.local.requestToken

	model = press(t, model, runes("."))

	if !model.remote.showHidden {
		t.Fatalf("'.' did not turn hidden files on for the focused pane")
	}
	if len(model.remote.entries) <= visible {
		t.Fatalf("hidden entries = %d, want more than the %d visible ones", len(model.remote.entries), visible)
	}
	if model.local.requestToken != localToken {
		t.Fatalf("toggling hidden files re-listed the unfocused pane too")
	}
	if model.local.showHidden {
		t.Fatalf("toggling hidden files changed the unfocused pane's setting")
	}
}

func TestParentAtRootDoesNothing(t *testing.T) {
	model := loadedModel(t, newScriptedEngine())
	model.focus = focusRemote
	model = settle(t, model, model.navigateTo(paneRemote, "/"))

	token := model.remote.requestToken
	updated, cmd := model.updateKey(tea.KeyMsg{Type: tea.KeyBackspace})
	model = updated.(Model)

	if cmd != nil {
		t.Fatalf("backspace at the root issued a listing")
	}
	if model.remote.requestToken != token || model.remote.loading {
		t.Fatalf("backspace at the root started a request")
	}
}

func TestEnterOnAFileDoesNothing(t *testing.T) {
	model := loadedModel(t, newScriptedEngine())
	model.focus = focusRemote
	model = settle(t, model, model.navigateTo(paneRemote, "/public_html/assets"))

	token := model.remote.requestToken
	updated, cmd := model.updateKey(tea.KeyMsg{Type: tea.KeyEnter})
	model = updated.(Model)

	if cmd != nil {
		t.Fatalf("enter on a file issued a listing")
	}
	if model.remote.requestToken != token {
		t.Fatalf("enter on a file started a request")
	}
}

func TestConnectFailureLeavesTheAppUsable(t *testing.T) {
	dialer := &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine(), err: errors.New("no route to host")}
	model := NewModel(localfs.New(), dialer, []session.Target{testTarget}, config.Default(), nil, nil, "")
	model.width, model.height = 120, 36

	model = settle(t, model, model.Init())

	if model.state != connFailed {
		t.Fatalf("state = %v after a failed dial, want failed", model.state)
	}
	if model.connected() {
		t.Fatalf("a failed dial must not report a connection")
	}
	if !model.statusErr || !strings.Contains(model.status, "no route to host") {
		t.Fatalf("status = %q (err=%v), want the dial failure", model.status, model.statusErr)
	}
	// The local pane is unaffected by a remote failure.
	if len(model.local.entries) == 0 {
		t.Fatalf("local pane must still work after a failed connect")
	}
	if view := model.View(); !strings.Contains(view, "Not connected") {
		t.Fatalf("remote pane should say it is not connected\n%s", view)
	}
}

func TestConnectFailureWithAnUnknownHostKeyOpensThePrompt(t *testing.T) {
	hostKeyErr := &session.UntrustedHostKeyError{
		Address:     "test.local:22",
		Algorithm:   "ssh-ed25519",
		Fingerprint: "SHA256:deadbeef",
		Key:         []byte("fake-key-bytes"),
	}
	dialer := &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine(), err: hostKeyErr}
	model := NewModel(localfs.New(), dialer, []session.Target{testTarget}, config.Default(), nil, nil, "")
	model.width, model.height = 120, 36

	model = settle(t, model, model.Init())

	if model.state != connFailed {
		t.Fatalf("state = %v after a failed dial, want failed", model.state)
	}
	if model.overlay != overlayHostKey {
		t.Fatalf("overlay = %v, want overlayHostKey for an unknown host key", model.overlay)
	}
	if model.hostKeyPrompt == nil || model.hostKeyPrompt.err != hostKeyErr {
		t.Fatalf("hostKeyPrompt = %+v, want it to carry the UntrustedHostKeyError", model.hostKeyPrompt)
	}
	if !model.hostKeyPrompt.target.SameConnection(testTarget) {
		t.Fatalf("hostKeyPrompt.target = %v, want %v", model.hostKeyPrompt.target, testTarget)
	}
	if model.statusErr {
		t.Fatalf("an unknown host key should offer a prompt, not the generic error path")
	}
}

// hostKeyRetryDialer fails the first Dial with err — an unknown host key,
// say — and succeeds on every call after that, modeling the real
// accept-once flow where a retry with a trusted key actually connects
// rather than hitting the exact same failure again.
type hostKeyRetryDialer struct {
	fs     vfs.FS
	engine transfer.Engine
	err    error
	calls  int
	creds  []session.Credentials
}

func (d *hostKeyRetryDialer) Dial(_ context.Context, _ session.Target, creds session.Credentials) (session.Conn, error) {
	d.calls++
	d.creds = append(d.creds, creds)
	if d.calls == 1 {
		return nil, d.err
	}
	return &stubConn{fs: d.fs, engine: d.engine, done: make(chan error, 1)}, nil
}

func TestHostKeyPromptAcceptOnceRedialsWithTheTrustedKey(t *testing.T) {
	hostKeyErr := &session.UntrustedHostKeyError{Address: "test.local:22", Key: []byte("fake-key-bytes")}
	dialer := &hostKeyRetryDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine(), err: hostKeyErr}
	model := NewModel(localfs.New(), dialer, []session.Target{testTarget}, config.Default(), nil, nil, "")
	model.width, model.height = 120, 36
	model = settle(t, model, model.Init())

	model = press(t, model, runes("y"))

	if model.overlay != overlayNone || model.hostKeyPrompt != nil {
		t.Fatalf("overlay/hostKeyPrompt did not clear on accept: overlay=%v prompt=%+v", model.overlay, model.hostKeyPrompt)
	}
	if !model.connected() {
		t.Fatalf("state = %v after accepting a host key the retry dial then honoured, want connected", model.state)
	}
	if len(dialer.creds) != 2 {
		t.Fatalf("dial calls = %d, want 2 (the original failure plus the retry)", len(dialer.creds))
	}
	retry := dialer.creds[1]
	if string(retry.TrustedHostKey) != "fake-key-bytes" || retry.RememberHostKey {
		t.Fatalf("retry creds = %+v, want TrustedHostKey set and RememberHostKey false", retry)
	}
}

func TestHostKeyPromptRememberRedialsWithRememberSet(t *testing.T) {
	hostKeyErr := &session.UntrustedHostKeyError{Address: "test.local:22", Key: []byte("fake-key-bytes")}
	dialer := &hostKeyRetryDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine(), err: hostKeyErr}
	model := NewModel(localfs.New(), dialer, []session.Target{testTarget}, config.Default(), nil, nil, "")
	model.width, model.height = 120, 36
	model = settle(t, model, model.Init())

	model = press(t, model, runes("r"))

	if len(dialer.creds) != 2 {
		t.Fatalf("dial calls = %d, want 2 (the original failure plus the retry)", len(dialer.creds))
	}
	retry := dialer.creds[1]
	if string(retry.TrustedHostKey) != "fake-key-bytes" || !retry.RememberHostKey {
		t.Fatalf("retry creds = %+v, want TrustedHostKey set and RememberHostKey true", retry)
	}
}

func TestHostKeyPromptCancelDropsItWithoutRedialing(t *testing.T) {
	hostKeyErr := &session.UntrustedHostKeyError{Address: "test.local:22", Key: []byte("fake-key-bytes")}
	dialer := &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine(), err: hostKeyErr}
	model := NewModel(localfs.New(), dialer, []session.Target{testTarget}, config.Default(), nil, nil, "")
	model.width, model.height = 120, 36
	model = settle(t, model, model.Init())

	model = press(t, model, runes("n"))

	if model.overlay != overlayNone || model.hostKeyPrompt != nil {
		t.Fatalf("overlay/hostKeyPrompt did not clear on cancel: overlay=%v prompt=%+v", model.overlay, model.hostKeyPrompt)
	}
	if len(dialer.creds) != 1 {
		t.Fatalf("dial calls = %d, want 1 (no redial on cancel)", len(dialer.creds))
	}
	if model.state != connFailed {
		t.Fatalf("state = %v after cancelling the prompt, want it to stay failed", model.state)
	}
}

func TestTransfersRefuseToStartWhileDisconnected(t *testing.T) {
	model, _ := loadedModelWithDialer(t, &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()})
	model = settle(t, model, model.disconnect())
	model = settle(t, model, func() tea.Msg { return disconnectedMsg{conn: model.conn} })

	model.focus = focusLocal
	model.local.entries = []domain.Entry{{Name: "a.txt", Size: 10}}
	model.local.cursor = 0

	model = press(t, model, runes("u"))

	if len(model.transfers) != 0 {
		t.Fatalf("queued %d transfers while disconnected, want none", len(model.transfers))
	}
	if !model.statusErr || !strings.Contains(model.status, "not connected") {
		t.Fatalf("status = %q, want a not-connected error", model.status)
	}
}

func TestDisconnectClearsTheRemoteSide(t *testing.T) {
	engine := newScriptedEngine()
	model, dialer := loadedModelWithDialer(t, &stubDialer{fs: fakefs.NewRemote(), engine: engine})
	model.focus = focusRemote
	if len(model.remote.entries) == 0 {
		t.Fatalf("expected the remote pane to be loaded before disconnecting")
	}

	conn := model.conn
	model = settle(t, model, model.disconnect())
	if !dialer.conns[0].closed {
		t.Fatalf("disconnect did not close the connection")
	}
	model = settle(t, model, func() tea.Msg { return disconnectedMsg{conn: conn} })

	if model.connected() || model.state != connDisconnected {
		t.Fatalf("state = %v after disconnect, want disconnected", model.state)
	}
	if model.conn != nil || model.remoteFS != nil || model.engine != nil {
		t.Fatalf("disconnect left a stale adapter wired in")
	}
	if len(model.remote.entries) != 0 || model.remote.path != "" {
		t.Fatalf("remote pane still shows %d entries at %q", len(model.remote.entries), model.remote.path)
	}
	if model.focus == focusRemote {
		t.Fatalf("focus stayed on a pane that no longer has contents")
	}
}

func TestDroppedConnectionFailsInFlightTransfers(t *testing.T) {
	model, _ := loadedModelWithDialer(t, &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()})
	model.transfers = []domain.Transfer{
		{ID: 1, BytesTotal: 1000, Status: domain.Active},
		{ID: 2, BytesTotal: 1000, Status: domain.Queued},
		{ID: 3, BytesTotal: 1000, BytesDone: 1000, Status: domain.Done},
	}

	next, _ := model.Update(disconnectedMsg{conn: model.conn, err: errors.New("connection reset by peer")})
	model = next.(Model)

	if model.state != connFailed {
		t.Fatalf("state = %v after a drop, want failed", model.state)
	}
	for _, id := range []int{1, 2} {
		row := model.transfers[id-1]
		if row.Status != domain.Failed {
			t.Fatalf("transfer %d status = %v after the drop, want Failed", id, row.Status)
		}
		if row.Message != "interrupted — waiting to reconnect" || !row.RetryOnReconnect {
			t.Fatalf("transfer %d recovery state = message %q retry=%v, want an interrupted transfer queued for reconnect", id, row.Message, row.RetryOnReconnect)
		}
	}
	if model.transfers[2].Status != domain.Done {
		t.Fatalf("a finished transfer must not be re-marked by a drop")
	}
	if !strings.Contains(model.status, "connection lost") {
		t.Fatalf("status = %q, want it to report the lost connection", model.status)
	}
}

func TestLateConnectionIsClosedNotUsed(t *testing.T) {
	model, dialer := loadedModelWithDialer(t, &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()})
	live := model.conn

	// A connection for a target the user has already moved away from.
	stale := &stubConn{fs: fakefs.NewRemote(), engine: newScriptedEngine(), done: make(chan error, 1)}
	other := session.Target{Name: "other", Protocol: "sftp", Host: "other.local", User: "allie"}

	next, cmd := model.Update(connectedMsg{target: other, conn: stale})
	model = next.(Model)
	if cmd != nil {
		cmd()
	}

	if model.conn != live {
		t.Fatalf("a stale connection replaced the live one")
	}
	if !stale.closed {
		t.Fatalf("a connection that arrived too late should be closed, not leaked")
	}
	_ = dialer
}

func TestConnectFormDisconnectsWhenConnected(t *testing.T) {
	model, _ := loadedModelWithDialer(t, &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()})

	model = openEditor(t, model, testTarget)
	if model.overlay != overlayConnect {
		t.Fatalf("c did not open the connect overlay")
	}

	model = press(t, model, tea.KeyMsg{Type: tea.KeyCtrlD})
	if model.overlay != overlayNone {
		t.Fatalf("ctrl+d did not close the overlay")
	}
	model = settle(t, model, func() tea.Msg { return disconnectedMsg{conn: model.conn} })
	if model.connected() {
		t.Fatalf("disconnecting left the model connected")
	}
}

func TestConnectFormFieldCursorWraps(t *testing.T) {
	model, _ := loadedModelWithDialer(t, &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()})
	model = openEditor(t, model, testTarget)

	// Password starts hidden (default auth is agent/key), so a full cycle is
	// fewer than connectFieldCount downs — count only the visible fields.
	visible := 0
	for f := connectField(0); f < connectFieldCount; f++ {
		if model.connectFieldVisible(f) {
			visible++
		}
	}
	for i := 0; i < visible; i++ {
		model = press(t, model, tea.KeyMsg{Type: tea.KeyDown})
	}
	if model.connectField != connectFieldName {
		t.Fatalf("after %d downs, field = %d, want name (%d)", visible, model.connectField, connectFieldName)
	}
	model = press(t, model, tea.KeyMsg{Type: tea.KeyUp})
	if model.connectField != connectFieldAction {
		t.Fatalf("after one up from name, field = %d, want the connect row (%d)", model.connectField, connectFieldAction)
	}
}

func TestConnectFormConnectsFromFields(t *testing.T) {
	dialer := &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()}
	model, _ := loadedModelWithDialer(t, dialer)
	model = openEditor(t, model, testTarget)

	// Form opens on Name; down past Protocol to Host, clear it, type a new host.
	model = press(t, model, tea.KeyMsg{Type: tea.KeyDown})
	model = press(t, model, tea.KeyMsg{Type: tea.KeyDown})
	model = press(t, model, tea.KeyMsg{Type: tea.KeyCtrlU})
	model = press(t, model, runes("ftp.example.com"))
	// Down to Port, then Username; clear and set the user.
	model = press(t, model, tea.KeyMsg{Type: tea.KeyDown})
	model = press(t, model, tea.KeyMsg{Type: tea.KeyDown})
	model = press(t, model, tea.KeyMsg{Type: tea.KeyCtrlU})
	model = press(t, model, runes("bob"))

	updated, _ := model.updateKey(tea.KeyMsg{Type: tea.KeyEnter, Alt: true})
	model = updated.(Model)
	if model.overlay != overlayNone {
		t.Fatalf("alt+enter did not close the overlay")
	}
	if model.target.Host != "ftp.example.com" || model.target.User != "bob" || model.target.Protocol != "sftp" {
		t.Fatalf("target = %+v, want host ftp.example.com user bob protocol sftp", model.target)
	}
	if model.state != connConnecting {
		t.Fatalf("state = %v after connect, want connecting", model.state)
	}
}

func TestConnectFormSavesProfile(t *testing.T) {
	var saved []config.Config
	save := func(c config.Config) error { saved = append(saved, c); return nil }

	dialer := &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()}
	model := NewModel(localfs.New(), dialer, []session.Target{testTarget}, config.Default(), save, nil, "")
	model.width, model.height = 120, 36

	model = openEditor(t, model, testTarget)
	model = press(t, model, tea.KeyMsg{Type: tea.KeyCtrlS})

	if model.overlay != overlayConnect {
		t.Fatalf("saving a profile closed the form, overlay = %v", model.overlay)
	}
	if len(model.profiles) != 1 {
		t.Fatalf("profiles = %d, want 1", len(model.profiles))
	}
	got := model.profiles[0]
	if got.Host != testTarget.Host || got.User != testTarget.User || got.Protocol != testTarget.Protocol {
		t.Fatalf("saved profile = %+v, want host/user/protocol from testTarget", got)
	}
	if len(saved) != 1 || len(saved[0].Profiles) != 1 {
		t.Fatalf("save was not persisted: saved = %+v", saved)
	}
	if saved[0].Profiles[0].Host != testTarget.Host {
		t.Fatalf("persisted profile host = %q, want %q", saved[0].Profiles[0].Host, testTarget.Host)
	}
}

func TestConnectionsEditLoadsProfileIntoForm(t *testing.T) {
	other := session.Target{Name: "other", Protocol: "ftp", Host: "other.example.com", Port: 2121, User: "otheruser", StartPath: "/incoming"}

	dialer := &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()}
	model := NewModel(localfs.New(), dialer, []session.Target{testTarget}, config.Default(), nil, nil, "")
	model.width, model.height = 120, 36
	model.profiles = []session.Target{other}

	model = press(t, model, runes("c"))
	if model.overlay != overlayConnections {
		t.Fatalf("c with a saved profile left overlay=%v, want the connections list", model.overlay)
	}

	model = press(t, model, tea.KeyMsg{Type: tea.KeyCtrlE})

	if model.overlay != overlayConnect {
		t.Fatalf("ctrl+e on a profile left overlay=%v, want the connect form", model.overlay)
	}
	if model.connectForm.host != other.Host || model.connectForm.username != other.User || model.connectForm.path != other.StartPath {
		t.Fatalf("editing a saved profile did not load its fields: form = %+v", model.connectForm)
	}
	if model.connectForm.name != other.Name {
		t.Fatalf("name = %q, want %q", model.connectForm.name, other.Name)
	}
	if connectProtocols[model.connectForm.protocol] != other.Protocol {
		t.Fatalf("protocol = %q, want %q", connectProtocols[model.connectForm.protocol], other.Protocol)
	}
}

// With nothing saved the manager still opens, so the import and new-connection
// rows are there to find; enter on the first row starts a blank form.
func TestConnectionsWithNoProfilesOffersNewConnection(t *testing.T) {
	model, _ := loadedModelWithDialer(t, &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()})

	model = press(t, model, runes("c"))
	if model.overlay != overlayConnections {
		t.Fatalf("c with no saved profiles left overlay=%v, want the connections list", model.overlay)
	}

	model = press(t, model, tea.KeyMsg{Type: tea.KeyEnter})
	if model.overlay != overlayConnect || model.connectForm.host != "" || model.connectForm.id != "" {
		t.Fatalf("enter on the New row: overlay=%v form=%+v, want a blank new connection", model.overlay, model.connectForm)
	}
}

func TestConnectionsEnterConnectsToSftpProfileDirectly(t *testing.T) {
	dialer := &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()}
	model := NewModel(localfs.New(), dialer, []session.Target{testTarget}, config.Default(), nil, nil, "")
	model.width, model.height = 120, 36
	model.profiles = []session.Target{testTarget} // sftp

	model = press(t, model, runes("c"))
	model = press(t, model, tea.KeyMsg{Type: tea.KeyEnter})

	if model.overlay != overlayNone {
		t.Fatalf("enter on an sftp profile left overlay=%v, want it dialing with no form", model.overlay)
	}
	if !model.connected() {
		t.Fatalf("enter on an sftp profile did not establish a connection (state=%v)", model.state)
	}
	if model.target.Host != testTarget.Host {
		t.Fatalf("target = %+v, want the picked profile", model.target)
	}
}

func TestConnectionsEnterFallsBackToFormForPasswordProfile(t *testing.T) {
	ftpProfile := session.Target{Name: "nas", Protocol: "ftp", Host: "nas.local", Port: 21, User: "bob", StartPath: "/"}
	dialer := &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()}
	model := NewModel(localfs.New(), dialer, []session.Target{testTarget}, config.Default(), nil, nil, "") // nil credstore
	model.width, model.height = 120, 36
	model.profiles = []session.Target{ftpProfile}

	model = press(t, model, runes("c"))
	model = press(t, model, tea.KeyMsg{Type: tea.KeyEnter})

	if model.overlay != overlayConnect {
		t.Fatalf("enter on a password profile with no stored password left overlay=%v, want the form", model.overlay)
	}
	if model.connectField != connectFieldPassword {
		t.Fatalf("form focus = %d, want the Password field (%d)", model.connectField, connectFieldPassword)
	}
	if model.connectForm.host != ftpProfile.Host {
		t.Fatalf("form host = %q, want it prefilled from the profile", model.connectForm.host)
	}
	if model.target.Host == ftpProfile.Host {
		t.Fatalf("target switched to the ftp profile — it should not dial until the password is entered")
	}
}

// Regression for issue #6: choosing password auth for an SFTP profile must
// survive saving and reopening it, rather than reverting to agent/key.
func TestConnectFormPersistsSftpPasswordAuth(t *testing.T) {
	var saved []config.Config
	save := func(c config.Config) error { saved = append(saved, c); return nil }
	dialer := &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()}
	model := NewModel(localfs.New(), dialer, []session.Target{testTarget}, config.Default(), save, nil, "")
	model.width, model.height = 120, 36

	model = openEditor(t, model, testTarget)
	model.connectForm.auth = authIndex(session.AuthPassword)
	model = press(t, model, tea.KeyMsg{Type: tea.KeyCtrlS})

	if len(model.profiles) != 1 || model.profiles[0].Auth != session.AuthPassword {
		t.Fatalf("saved profiles = %+v, want one with password auth", model.profiles)
	}
	if got := profilesToConfig(model.profiles)[0].Auth; got != session.AuthPassword {
		t.Fatalf("persisted auth = %q, want %q", got, session.AuthPassword)
	}
	reloaded := profilesFromConfig(profilesToConfig(model.profiles))

	model.openConnectFormFor(reloaded[0], connectFieldName)
	if got := model.connectAuthMode(); got != "password" {
		t.Fatalf("reopened form auth = %q, want password", got)
	}
}

func TestConnectionsEnterAsksForPasswordOnSftpPasswordProfile(t *testing.T) {
	profile := testTarget
	profile.Auth = session.AuthPassword
	dialer := &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()}
	model := NewModel(localfs.New(), dialer, []session.Target{testTarget}, config.Default(), nil, nil, "") // nil credstore
	model.width, model.height = 120, 36
	model.profiles = []session.Target{profile}

	model = press(t, model, runes("c"))
	model = press(t, model, tea.KeyMsg{Type: tea.KeyEnter})

	if model.overlay != overlayConnect || model.connectField != connectFieldPassword {
		t.Fatalf("enter on an sftp password profile left overlay=%v field=%d, want the form on Password", model.overlay, model.connectField)
	}
	if got := model.connectAuthMode(); got != "password" {
		t.Fatalf("form auth = %q, want password", got)
	}
}

func TestConnectionsNewRowOpensBlankForm(t *testing.T) {
	dialer := &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()}
	model := NewModel(localfs.New(), dialer, []session.Target{testTarget}, config.Default(), nil, nil, "")
	model.width, model.height = 120, 36
	model.profiles = []session.Target{testTarget}

	model = press(t, model, runes("c"))
	model = press(t, model, tea.KeyMsg{Type: tea.KeyDown}) // onto the "New connection" row
	model = press(t, model, tea.KeyMsg{Type: tea.KeyEnter})

	if model.overlay != overlayConnect {
		t.Fatalf("the New row left overlay=%v, want the connect form", model.overlay)
	}
	if model.connectForm.host != "" || model.connectForm.name != "" || model.connectForm.id != "" {
		t.Fatalf("New must be blank, not prefilled from the connected server: %+v", model.connectForm)
	}
}

func TestConnectFormTypedNameIsSavedVerbatim(t *testing.T) {
	dialer := &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()}
	model := NewModel(localfs.New(), dialer, []session.Target{testTarget}, config.Default(), nil, nil, "")
	model.width, model.height = 120, 36

	model = openEditor(t, model, testTarget) // opens on Name
	model = press(t, model, tea.KeyMsg{Type: tea.KeyCtrlU})
	model = press(t, model, runes("Home NAS"))
	model = press(t, model, tea.KeyMsg{Type: tea.KeyCtrlS})

	if len(model.profiles) != 1 {
		t.Fatalf("profiles = %d, want 1", len(model.profiles))
	}
	if got := model.profiles[0].Name; got != "Home NAS" {
		t.Fatalf("saved profile name = %q, want the typed name", got)
	}
}

func TestConnectFormDeletesProfile(t *testing.T) {
	var saved []config.Config
	save := func(c config.Config) error { saved = append(saved, c); return nil }

	dialer := &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()}
	model := NewModel(localfs.New(), dialer, []session.Target{testTarget}, config.Default(), save, nil, "")
	model.width, model.height = 120, 36
	withID := testTarget
	withID.ID = "p1"
	model.profiles = []session.Target{withID}

	model = press(t, model, runes("c"))
	if model.overlay != overlayConnections {
		t.Fatalf("c left overlay=%v, want the connections list", model.overlay)
	}

	// ctrl+x asks first; enter confirms. See TestConnectionsDeleteAsksFirst.
	model = press(t, model, tea.KeyMsg{Type: tea.KeyCtrlX})
	if len(model.profiles) != 1 {
		t.Fatalf("ctrl+x deleted a profile without asking: %d left", len(model.profiles))
	}
	model = press(t, model, tea.KeyMsg{Type: tea.KeyEnter})

	if len(model.profiles) != 0 {
		t.Fatalf("profiles = %d after delete, want 0", len(model.profiles))
	}
	if len(saved) != 1 || len(saved[0].Profiles) != 0 {
		t.Fatalf("delete was not persisted: saved = %+v", saved)
	}
}

func TestNewModelLoadsProfilesFromConfig(t *testing.T) {
	cfg := config.Default()
	cfg.Profiles = []config.Profile{
		{ID: "p1", Name: "bob@ftp.example.com (sftp)", Protocol: "sftp", Host: "ftp.example.com", Port: 2222, User: "bob", StartPath: "/home/bob"},
	}
	dialer := &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()}
	model := NewModel(localfs.New(), dialer, nil, cfg, nil, nil, "")

	if len(model.profiles) != 1 {
		t.Fatalf("profiles = %d, want 1", len(model.profiles))
	}
	got := model.profiles[0]
	if got.Host != "ftp.example.com" || got.Port != 2222 || got.User != "bob" || got.StartPath != "/home/bob" || got.Protocol != "sftp" {
		t.Fatalf("loaded profile = %+v, want the config values", got)
	}

	if snap := model.snapshotConfig().Profiles; !reflect.DeepEqual(snap, cfg.Profiles) {
		t.Fatalf("snapshotConfig round trip = %+v, want %+v", snap, cfg.Profiles)
	}
}

func TestConnectFormFirstKeystrokeReplacesPrefilledText(t *testing.T) {
	model, _ := loadedModelWithDialer(t, &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()})
	model = openEditor(t, model, testTarget)
	model = press(t, model, tea.KeyMsg{Type: tea.KeyDown}) // Protocol
	model = press(t, model, tea.KeyMsg{Type: tea.KeyDown}) // Host, prefilled "test.local"

	// No ctrl+u: the first character typed should replace the prefilled
	// value, not land at the cursor inside it.
	model = press(t, model, runes("x"))
	if model.connectForm.host != "x" {
		t.Fatalf("host after first keystroke = %q, want %q", model.connectForm.host, "x")
	}

	// A second keystroke inserts normally, since the field is no longer fresh.
	model = press(t, model, runes("y"))
	if model.connectForm.host != "xy" {
		t.Fatalf("host after second keystroke = %q, want %q", model.connectForm.host, "xy")
	}
}

func TestConnectFormBackspaceOnPrefilledTextDoesNotArmReplace(t *testing.T) {
	model, _ := loadedModelWithDialer(t, &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()})
	model = openEditor(t, model, testTarget)
	model = press(t, model, tea.KeyMsg{Type: tea.KeyDown}) // Protocol
	model = press(t, model, tea.KeyMsg{Type: tea.KeyDown}) // Host, prefilled "test.local"

	// Editing via backspace, rather than typing, must not leave the field
	// armed to wipe itself on the next keystroke.
	model = press(t, model, tea.KeyMsg{Type: tea.KeyBackspace})
	model = press(t, model, runes("x"))
	if model.connectForm.host != "test.locax" {
		t.Fatalf("host = %q, want backspace-then-type to edit in place", model.connectForm.host)
	}
}

func TestConnectFieldDisplayInsertsCaret(t *testing.T) {
	model, _ := loadedModelWithDialer(t, &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()})
	model = openEditor(t, model, testTarget)
	model = press(t, model, tea.KeyMsg{Type: tea.KeyDown}) // Protocol
	model = press(t, model, tea.KeyMsg{Type: tea.KeyDown}) // Host
	if got := model.connectFieldDisplay(connectFieldHost); got != "test.local|" {
		t.Fatalf("host display = %q, want a caret after the value", got)
	}
}

func TestConnectFormRejectsEmptyHost(t *testing.T) {
	model, _ := loadedModelWithDialer(t, &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()})
	model = openEditor(t, model, testTarget)
	model = press(t, model, tea.KeyMsg{Type: tea.KeyDown}) // Protocol
	model = press(t, model, tea.KeyMsg{Type: tea.KeyDown}) // Host
	model = press(t, model, tea.KeyMsg{Type: tea.KeyCtrlU})

	updated, _ := model.updateKey(tea.KeyMsg{Type: tea.KeyEnter, Alt: true})
	model = updated.(Model)
	if model.overlay != overlayConnect {
		t.Fatalf("empty host should keep the form open, overlay = %v", model.overlay)
	}
	if !model.statusErr {
		t.Fatalf("empty host should set an error")
	}
}

func TestConnectFormRendersFields(t *testing.T) {
	model, _ := loadedModelWithDialer(t, &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()})
	model = openEditor(t, model, testTarget)

	plain := ansi.Strip(model.View())
	for _, want := range []string{
		"connect", "Name", "Protocol", "Host", "Port", "Username",
		"Auth", "Identity", "Start Path", "Advanced", "Save & connect", "sftp",
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("connect form is missing %q", want)
		}
	}
	// The default auth is agent/key, so Password has nothing to do yet; the
	// protocol is sftp, so the FTPS-only fields have nothing to do either.
	// Known Hosts sits behind the Advanced toggle.
	for _, absent := range []string{"Password", "Verify", "CA File", "Known Hosts"} {
		if strings.Contains(plain, absent) {
			t.Errorf("connect form shows %q when it should be hidden", absent)
		}
	}
}

func TestConnectFormPasswordFieldVisibilityFollowsAuthChoice(t *testing.T) {
	model, _ := loadedModelWithDialer(t, &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()})
	model = openEditor(t, model, testTarget)

	if model.connectFieldVisible(connectFieldPassword) {
		t.Fatalf("password field visible before choosing password auth")
	}
	if !model.connectFieldVisible(connectFieldAuth) {
		t.Fatalf("auth field should be visible for sftp")
	}

	model.connectField = connectFieldAuth
	model = press(t, model, tea.KeyMsg{Type: tea.KeyRight})

	if connectAuthChoices[model.connectForm.auth] != "password" {
		t.Fatalf("auth = %q, want password", connectAuthChoices[model.connectForm.auth])
	}
	if !model.connectFieldVisible(connectFieldPassword) {
		t.Fatalf("password field should be visible once password auth is chosen")
	}
	if !strings.Contains(ansi.Strip(model.View()), "Password") {
		t.Errorf("connect form should show Password once password auth is chosen")
	}
}

func TestConnectFormAuthFieldOnlyOfferedForSFTP(t *testing.T) {
	model, _ := loadedModelWithDialer(t, &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()})
	model = openEditor(t, model, testTarget)
	model.connectField = connectFieldProtocol
	model = press(t, model, tea.KeyMsg{Type: tea.KeyRight}) // sftp -> ftp

	if model.connectFieldVisible(connectFieldAuth) {
		t.Fatalf("auth field should be hidden for ftp, which has only one auth method")
	}
	if model.connectAuthMode() != "password" {
		t.Fatalf("auth mode = %q, want password for ftp", model.connectAuthMode())
	}
	if !model.connectFieldVisible(connectFieldPassword) {
		t.Fatalf("password field should be visible for ftp")
	}
}

func TestConnectFormIdentityAndKnownHostsVisibility(t *testing.T) {
	model, _ := loadedModelWithDialer(t, &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()})
	model = openEditor(t, model, testTarget)

	// Default auth is agent/key: Identity is offered for SFTP. Known Hosts sits
	// behind the Advanced toggle.
	if !model.connectFieldVisible(connectFieldIdentity) {
		t.Fatalf("identity field should be visible for sftp with agent/key auth")
	}
	if model.connectFieldVisible(connectFieldKnownHosts) {
		t.Fatalf("known hosts should stay hidden until Advanced is opened")
	}
	model.connectForm.advanced = true
	if !model.connectFieldVisible(connectFieldKnownHosts) {
		t.Fatalf("known hosts field should be visible for sftp once Advanced is open")
	}

	// Switching to password auth: there is no key to name a file for.
	model.connectField = connectFieldAuth
	model = press(t, model, tea.KeyMsg{Type: tea.KeyRight})
	if model.connectFieldVisible(connectFieldIdentity) {
		t.Fatalf("identity field should be hidden once password auth is chosen")
	}
	if !model.connectFieldVisible(connectFieldKnownHosts) {
		t.Fatalf("known hosts field should stay visible under password auth (host key verification still happens)")
	}

	// Neither applies outside SFTP.
	model.connectField = connectFieldProtocol
	model = press(t, model, tea.KeyMsg{Type: tea.KeyRight}) // sftp -> ftp
	if model.connectFieldVisible(connectFieldIdentity) || model.connectFieldVisible(connectFieldKnownHosts) {
		t.Fatalf("identity/known-hosts fields should be hidden for ftp")
	}
}

func TestConnectFormIdentityCanUseHighlightedLocalFile(t *testing.T) {
	model, _ := loadedModelWithDialer(t, &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()})
	model.local.path = "/home/allie/.ssh"
	model.local.entries = []domain.Entry{{Name: "id_ed25519", Kind: domain.EntryFile}}
	model.local.cursor = 0
	model = openEditor(t, model, testTarget)
	model.connectField = connectFieldIdentity

	model = press(t, model, tea.KeyMsg{Type: tea.KeyCtrlB})

	if !model.connectIdentityBrowse {
		t.Fatalf("ctrl+b should open the visible identity browser")
	}
	if plain := ansi.Strip(model.View()); !strings.Contains(plain, "choose identity file") || !strings.Contains(plain, "Choose identity file  /home/allie/.ssh") {
		t.Fatalf("identity browser should be visible after ctrl+b")
	}
	model = press(t, model, tea.KeyMsg{Type: tea.KeyEnter})

	if model.connectForm.identity != "/home/allie/.ssh/id_ed25519" {
		t.Fatalf("identity = %q, want highlighted local key file", model.connectForm.identity)
	}
	if model.connectIdentityBrowse {
		t.Fatalf("identity browser should close after choosing a file")
	}
	if model.connectCursor != len([]rune(model.connectForm.identity)) {
		t.Fatalf("cursor = %d, want end of identity path", model.connectCursor)
	}
	if model.statusErr || !strings.Contains(model.status, "identity file") {
		t.Fatalf("status = %q err=%v, want successful identity browse status", model.status, model.statusErr)
	}
	if !strings.Contains(ansi.Strip(model.View()), "^B") {
		t.Fatalf("identity field should show the ctrl+b browse hint")
	}
}

func TestConnectFormIdentityBrowseOpensHighlightedLocalDirectory(t *testing.T) {
	local := fakefs.NewRemote()
	model := loadedModelOver(t, local, fakefs.NewRemote(), newScriptedEngine())
	model.local.path = "/"
	model.local.entries = []domain.Entry{{Name: "public_html", Kind: domain.EntryDir}}
	model.local.cursor = 0
	model = openEditor(t, model, testTarget)
	model.connectField = connectFieldIdentity

	model = press(t, model, tea.KeyMsg{Type: tea.KeyCtrlB})
	if !model.connectIdentityBrowse {
		t.Fatalf("ctrl+b should open the visible identity browser")
	}
	model = press(t, model, tea.KeyMsg{Type: tea.KeyEnter})

	if model.connectForm.identity != "" {
		t.Fatalf("identity = %q after browsing a directory, want unchanged blank", model.connectForm.identity)
	}
	if model.local.path != "/" {
		t.Fatalf("local pane path = %q, want main local pane left alone", model.local.path)
	}
	if model.connectIdentityPane.path != "/public_html" {
		t.Fatalf("identity browser path = %q, want to browse into /public_html", model.connectIdentityPane.path)
	}
	if model.connectField != connectFieldIdentity {
		t.Fatalf("connect field = %v, want Identity to stay focused after browsing", model.connectField)
	}
	if !model.connectIdentityBrowse {
		t.Fatalf("identity browser should stay open after entering a directory")
	}
	if model.statusErr {
		t.Fatalf("status = %q err=%v, want browsing a directory to stay non-error", model.status, model.statusErr)
	}
}

func TestConnectFormIdentityBrowserCanGoUpDirectoryTreeWithBackspace(t *testing.T) {
	local := fakefs.NewRemote()
	model := loadedModelOver(t, local, fakefs.NewRemote(), newScriptedEngine())
	model.local.path = "/public_html"
	model.local.entries = []domain.Entry{{Name: "assets", Kind: domain.EntryDir}}
	model.local.cursor = 0
	model = openEditor(t, model, testTarget)
	model.connectField = connectFieldIdentity
	model = press(t, model, tea.KeyMsg{Type: tea.KeyCtrlB})
	if got := model.connectIdentityPane.entries[0].Name; got != parentEntryName {
		t.Fatalf("first identity browser entry = %q, want parent row", got)
	}

	model = press(t, model, tea.KeyMsg{Type: tea.KeyBackspace})

	if model.local.path != "/public_html" {
		t.Fatalf("local pane path = %q, want main local pane left alone", model.local.path)
	}
	if model.connectIdentityPane.path != "/" {
		t.Fatalf("identity browser path = %q, want parent /", model.connectIdentityPane.path)
	}
	if !model.connectIdentityBrowse {
		t.Fatalf("identity browser should stay open after going up")
	}
}

func TestConnectFormIdentityBrowserParentRowGoesUpDirectoryTree(t *testing.T) {
	local := fakefs.NewRemote()
	model := loadedModelOver(t, local, fakefs.NewRemote(), newScriptedEngine())
	model.local.path = "/public_html"
	model.local.entries = []domain.Entry{{Name: "assets", Kind: domain.EntryDir}}
	model.local.cursor = 0
	model = openEditor(t, model, testTarget)
	model.connectField = connectFieldIdentity
	model = press(t, model, tea.KeyMsg{Type: tea.KeyCtrlB})
	model.connectIdentityPane.cursor = 0

	model = press(t, model, tea.KeyMsg{Type: tea.KeyEnter})

	if model.local.path != "/public_html" {
		t.Fatalf("local pane path = %q, want main local pane left alone", model.local.path)
	}
	if model.connectIdentityPane.path != "/" {
		t.Fatalf("identity browser path = %q, want parent /", model.connectIdentityPane.path)
	}
	if len(model.connectIdentityPane.entries) > 0 && model.connectIdentityPane.entries[0].Name == parentEntryName {
		t.Fatalf("root identity browser should not show a parent row")
	}
}

func TestConnectFormFTPSVerifyAndCAVisibility(t *testing.T) {
	model, _ := loadedModelWithDialer(t, &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()})
	model = openEditor(t, model, testTarget)
	model.connectForm.advanced = true

	if model.connectFieldVisible(connectFieldFTPSVerify) || model.connectFieldVisible(connectFieldFTPSCA) {
		t.Fatalf("FTPS fields should be hidden for sftp")
	}

	model.connectField = connectFieldProtocol
	model = press(t, model, tea.KeyMsg{Type: tea.KeyRight})
	model = press(t, model, tea.KeyMsg{Type: tea.KeyRight}) // sftp -> ftp -> ftps

	if !model.connectFieldVisible(connectFieldFTPSVerify) {
		t.Fatalf("verify field should be visible for ftps")
	}
	if !model.connectFieldVisible(connectFieldFTPSCA) {
		t.Fatalf("CA field should be visible for ftps while verify is on")
	}

	model.connectField = connectFieldFTPSVerify
	model = press(t, model, tea.KeyMsg{Type: tea.KeyRight}) // verify -> insecure
	if model.connectFieldVisible(connectFieldFTPSCA) {
		t.Fatalf("CA field should be hidden once verify is set to insecure")
	}
}

func TestConnectFormConnectsWithIdentityAndKnownHostsOverrides(t *testing.T) {
	dialer := &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()}
	model, _ := loadedModelWithDialer(t, dialer)
	model = openEditor(t, model, testTarget)

	model.connectForm.advanced = true
	model.connectField = connectFieldIdentity
	model = press(t, model, runes("/tmp/my_key"))
	model.connectField = connectFieldKnownHosts
	model = press(t, model, runes("/tmp/my_known_hosts"))

	updated, cmd := model.updateKey(tea.KeyMsg{Type: tea.KeyEnter, Alt: true})
	model = settle(t, updated.(Model), cmd)

	if model.overlay != overlayNone {
		t.Fatalf("alt+enter did not close the overlay")
	}
	got := dialer.creds[len(dialer.creds)-1]
	if got.IdentityFile != "/tmp/my_key" || got.KnownHostsPath != "/tmp/my_known_hosts" {
		t.Fatalf("credentials = %+v, want the typed identity/known-hosts overrides", got)
	}
}

func TestConnectFormConnectsWithFTPSCAAndInsecureOverrides(t *testing.T) {
	dialer := &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()}
	model, _ := loadedModelWithDialer(t, dialer)
	model = openEditor(t, model, testTarget)

	model.connectForm.advanced = true
	model.connectField = connectFieldProtocol
	model = press(t, model, tea.KeyMsg{Type: tea.KeyRight})
	model = press(t, model, tea.KeyMsg{Type: tea.KeyRight}) // sftp -> ftp -> ftps
	model.connectField = connectFieldPassword
	model = press(t, model, runes("s3cret"))
	model.connectField = connectFieldFTPSCA
	model = press(t, model, runes("/tmp/ca.pem"))

	updated, cmd := model.updateKey(tea.KeyMsg{Type: tea.KeyEnter, Alt: true})
	model = settle(t, updated.(Model), cmd)

	if model.overlay != overlayNone {
		t.Fatalf("alt+enter did not close the overlay")
	}
	got := dialer.creds[len(dialer.creds)-1]
	if got.FTPSCAFile != "/tmp/ca.pem" || got.FTPSInsecure {
		t.Fatalf("credentials = %+v, want the typed CA file and insecure left off", got)
	}

	// Connecting saved the profile. Reopen it, flip Verify to insecure and
	// reconnect.
	if len(model.profiles) != 1 || model.profiles[0].FTPSCAFile != "/tmp/ca.pem" {
		t.Fatalf("the CA file was not saved with the profile: %+v", model.profiles)
	}
	model = openEditor(t, model, model.profiles[0])
	model.connectField = connectFieldFTPSVerify
	model = press(t, model, tea.KeyMsg{Type: tea.KeyRight})

	updated, cmd = model.updateKey(tea.KeyMsg{Type: tea.KeyEnter, Alt: true})
	model = settle(t, updated.(Model), cmd)

	got = dialer.creds[len(dialer.creds)-1]
	if !got.FTPSInsecure {
		t.Fatalf("credentials = %+v, want FTPSInsecure set once Verify is switched to insecure", got)
	}
}

func TestConnectFormConnectsWithTypedPasswordAuth(t *testing.T) {
	dialer := &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()}
	model, _ := loadedModelWithDialer(t, dialer)
	model = openEditor(t, model, testTarget)

	model.connectField = connectFieldAuth
	model = press(t, model, tea.KeyMsg{Type: tea.KeyRight}) // agent/key -> password
	model.connectField = connectFieldPassword
	model = press(t, model, runes("hunter2"))

	updated, cmd := model.updateKey(tea.KeyMsg{Type: tea.KeyEnter, Alt: true})
	model = settle(t, updated.(Model), cmd)

	if model.overlay != overlayNone {
		t.Fatalf("alt+enter did not close the overlay")
	}
	if len(dialer.creds) == 0 {
		t.Fatalf("Dial was never called")
	}
	got := dialer.creds[len(dialer.creds)-1]
	if got.Password != "hunter2" || !got.PasswordOnly {
		t.Fatalf("credentials = %+v, want password hunter2 with PasswordOnly set", got)
	}
}

func TestConnectFormFTPCredentialsAreNotPasswordOnly(t *testing.T) {
	dialer := &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()}
	model, _ := loadedModelWithDialer(t, dialer)
	model = openEditor(t, model, testTarget)

	model.connectField = connectFieldProtocol
	model = press(t, model, tea.KeyMsg{Type: tea.KeyRight}) // sftp -> ftp
	model.connectField = connectFieldPassword
	model = press(t, model, runes("s3cret"))

	updated, cmd := model.updateKey(tea.KeyMsg{Type: tea.KeyEnter, Alt: true})
	model = settle(t, updated.(Model), cmd)

	if model.overlay != overlayNone {
		t.Fatalf("alt+enter did not close the overlay")
	}
	got := dialer.creds[len(dialer.creds)-1]
	if got.Password != "s3cret" || got.PasswordOnly {
		t.Fatalf("credentials = %+v, want password s3cret without PasswordOnly (FTP has no agent/key to skip)", got)
	}
}

func TestConnectFormRejectsPasswordAuthWithoutAPassword(t *testing.T) {
	model, _ := loadedModelWithDialer(t, &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()})
	model = openEditor(t, model, testTarget)
	model.connectField = connectFieldAuth
	model = press(t, model, tea.KeyMsg{Type: tea.KeyRight}) // agent/key -> password

	updated, _ := model.updateKey(tea.KeyMsg{Type: tea.KeyEnter, Alt: true})
	model = updated.(Model)

	if model.overlay != overlayConnect {
		t.Fatalf("password auth with no password should keep the form open, overlay = %v", model.overlay)
	}
	if !model.statusErr {
		t.Fatalf("password auth with no password should set an error")
	}
}

func TestReconnectingClosesThePreviousConnection(t *testing.T) {
	dialer := &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()}
	model, _ := loadedModelWithDialer(t, dialer)
	first := model.conn

	model = settle(t, model, model.connect(testTarget, session.Credentials{}))

	if !dialer.conns[0].closed {
		t.Fatalf("reconnecting left the previous connection open")
	}
	if model.conn == first {
		t.Fatalf("reconnecting reused the old connection")
	}
	if !model.connected() {
		t.Fatalf("state = %v after reconnecting, want connected", model.state)
	}
}

func TestReconnectingFailsInFlightTransfersFromThePreviousConnection(t *testing.T) {
	dialer := &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()}
	model, _ := loadedModelWithDialer(t, dialer)
	model.transfers = []domain.Transfer{
		{ID: 1, BytesTotal: 1000, Status: domain.Active},
		{ID: 2, BytesTotal: 1000, Status: domain.Queued},
		{ID: 3, BytesTotal: 1000, BytesDone: 1000, Status: domain.Done},
	}

	// Reconnecting tears down the old connection synchronously; its
	// transfers must be failed right away rather than waiting on a
	// disconnectedMsg that applyDisconnected's staleness check would drop
	// once m.conn already names the new connection.
	model = settle(t, model, model.connect(testTarget, session.Credentials{}))

	for _, id := range []int{1, 2} {
		row := model.transfers[id-1]
		if row.Status != domain.Failed {
			t.Fatalf("transfer %d status = %v after reconnecting, want Failed", id, row.Status)
		}
		if row.Message != "reconnecting" {
			t.Fatalf("transfer %d message = %q, want reconnecting", id, row.Message)
		}
	}
	if model.transfers[2].Status != domain.Done {
		t.Fatalf("the already-finished transfer changed status: %v", model.transfers[2].Status)
	}

	// The old connection's own disconnectedMsg, arriving after we already
	// moved on, must not double-report or otherwise disturb the new one.
	model = settle(t, model, func() tea.Msg { return disconnectedMsg{conn: dialer.conns[0], err: nil} })
	if !model.connected() {
		t.Fatalf("a stale disconnect from the old connection broke the new one: state=%v", model.state)
	}
}

func TestStartQueuedTransfersIsANoopWhileDisconnected(t *testing.T) {
	model, _ := loadedModelWithDialer(t, &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()})
	model = settle(t, model, model.disconnect())
	model = settle(t, model, func() tea.Msg { return disconnectedMsg{conn: model.conn} })

	// Transfers left over from the connection that just ended must not be
	// handed to an engine that no longer exists.
	model.transfers = []domain.Transfer{{ID: 1, BytesTotal: 1000, Status: domain.Queued}}
	model.startQueuedTransfers()

	if got := countStatus(model.transfers, domain.Active); got != 0 {
		t.Fatalf("%d transfers went active while disconnected", got)
	}
	if model.transfers[0].Status != domain.Queued {
		t.Fatalf("transfer status = %v, want it left Queued", model.transfers[0].Status)
	}
}

func TestStaleDisconnectDoesNotTearDownTheLiveConnection(t *testing.T) {
	dialer := &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()}
	model, _ := loadedModelWithDialer(t, dialer)
	old := model.conn

	model = settle(t, model, model.connect(testTarget, session.Credentials{}))
	live := model.conn
	if live == old {
		t.Fatalf("reconnect did not produce a new connection")
	}

	// The previous connection's watcher reports in after the new one is up.
	next, _ := model.Update(disconnectedMsg{conn: old, err: errors.New("old connection closed")})
	model = next.(Model)

	if model.conn != live {
		t.Fatalf("a stale disconnect tore down the live connection")
	}
	if !model.connected() {
		t.Fatalf("state = %v after a stale disconnect, want still connected", model.state)
	}
}

// TestQueuingOnlyFilesStillQueuesInstantly pins the common case: a
// selection with no folders in it queues immediately, exactly as before
// recursive folders existed -- no scan, no overlay.
func TestQueuingOnlyFilesStillQueuesInstantly(t *testing.T) {
	engine := newScriptedEngine()
	model, _ := loadedModelWithDialer(t, &stubDialer{fs: fakefs.NewRemote(), engine: engine})
	model.focus = focusLocal
	model.local.path = "/tmp"
	model.local.entries = []domain.Entry{{Name: "file.txt", Kind: domain.EntryFile, Size: 1234}}
	model.local.selected = map[string]bool{"file.txt": true}

	model = press(t, model, runes("u"))

	if model.overlay != overlayNone {
		t.Fatalf("a file-only selection should not open the preflight overlay")
	}
	if len(model.transfers) != 1 || model.transfers[0].BytesTotal != 1234 {
		t.Fatalf("transfers = %+v, want just the file queued with its real size", model.transfers)
	}
}

// TestQueuingAFolderOpensAPreflightSummaryAndConfirmingQueuesEveryFile
// exercises the recursive path end to end against fakefs's nested tree:
// /public_html (48212+18420+87 bytes across 3 files) plus its two
// subfolders assets (3 files) and uploads (2 files) -- 8 files, 3 folders.
func TestQueuingAFolderOpensAPreflightSummaryAndConfirmingQueuesEveryFile(t *testing.T) {
	engine := newScriptedEngine()
	model := loadedModelOver(t, localfs.New(), fakefs.NewRemote(), engine)
	model.focus = focusRemote
	model.local.path = "/dest"
	model = settle(t, model, model.navigateTo(paneRemote, "/"))
	model.remote.selected = map[string]bool{"public_html": true}

	updated, cmd := model.updateKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")})
	model = updated.(Model)
	if cmd == nil {
		t.Fatalf("queuing a folder did not start a scan")
	}
	model = settle(t, model, cmd)

	if model.overlay != overlayPreflight || model.preflight == nil {
		t.Fatalf("expected the preflight overlay to open after the scan settled: overlay=%v preflight=%v", model.overlay, model.preflight)
	}
	if len(model.preflight.files) != 8 {
		t.Fatalf("scanned %d files, want 8", len(model.preflight.files))
	}
	if model.preflight.folders != 3 {
		t.Fatalf("scanned %d folders, want 3 (public_html, assets, uploads)", model.preflight.folders)
	}
	if len(model.transfers) != 0 {
		t.Fatalf("nothing should be queued before confirming: %d transfers", len(model.transfers))
	}

	model = press(t, model, tea.KeyMsg{Type: tea.KeyEnter})

	if model.overlay != overlayNone || model.preflight != nil {
		t.Fatalf("confirming should close the overlay and clear the scan: overlay=%v preflight=%v", model.overlay, model.preflight)
	}
	if len(model.transfers) != 8 {
		t.Fatalf("queued %d transfers, want 8", len(model.transfers))
	}
	var found bool
	for _, tr := range model.transfers {
		if tr.Source != "/public_html/assets/logo.png" {
			continue
		}
		found = true
		if tr.Destination != "/dest/public_html/assets/logo.png" {
			t.Fatalf("destination = %q, want the same nested path under /dest", tr.Destination)
		}
		if tr.BytesTotal != 348801 {
			t.Fatalf("BytesTotal = %d, want 348801", tr.BytesTotal)
		}
	}
	if !found {
		t.Fatalf("expected the nested file logo.png among the queued transfers: %+v", model.transfers)
	}
}

func TestCancelingAPreflightQueuesNothing(t *testing.T) {
	engine := newScriptedEngine()
	model := loadedModelOver(t, localfs.New(), fakefs.NewRemote(), engine)
	model.focus = focusRemote
	model = settle(t, model, model.navigateTo(paneRemote, "/"))
	model.remote.selected = map[string]bool{"public_html": true}

	updated, cmd := model.updateKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")})
	model = updated.(Model)
	model = settle(t, model, cmd)
	if model.overlay != overlayPreflight {
		t.Fatalf("expected the preflight overlay to be open")
	}

	model = press(t, model, tea.KeyMsg{Type: tea.KeyEsc})

	if model.overlay != overlayNone || model.preflight != nil {
		t.Fatalf("canceling should close the overlay and clear the scan: overlay=%v preflight=%v", model.overlay, model.preflight)
	}
	if len(model.transfers) != 0 {
		t.Fatalf("canceling the preflight queued %d transfers, want none", len(model.transfers))
	}
}

// TestQueuingAnEmptyFolderNeedsNoConfirmation covers a scan result with no
// files (every selected folder was empty): no overlay, just a direct
// status. fakefs's fixture has no empty directory to select through the
// real key-press path, so this drives applyPreflightScan directly with the
// result such a scan would produce.
func TestQueuingAnEmptyFolderNeedsNoConfirmation(t *testing.T) {
	model := loadedModel(t, newScriptedEngine())

	model.applyPreflightScan(preflightScanMsg{scan: preflightScan{direction: domain.Download, folders: 1}})

	if model.overlay != overlayNone || model.preflight != nil {
		t.Fatalf("an empty scan result should not open the preflight overlay: overlay=%v preflight=%v", model.overlay, model.preflight)
	}
	if !strings.Contains(model.status, "empty folder") {
		t.Fatalf("status = %q, want it to mention the empty folder(s)", model.status)
	}
}

// TestFirstFileRowMatchesTheRenderedLayout pins the mouse row mapping to what
// the view actually draws.
//
// firstFileRow is a constant asserting how tall the chrome above the file
// panes is. Nothing enforced that, and it was wrong: the topbar laid itself
// out against the full width while its style added a column of padding on each
// side, so it wrapped onto a second row and shifted every row below it. The
// pane header and the column header wrapped at narrow widths too. Because the
// final view is clamped to the terminal height, a wrap is invisible — it just
// pushes the status bar off the bottom — so only a check like this catches it.
func TestFirstFileRowMatchesTheRenderedLayout(t *testing.T) {
	// The marker goes in the mode column, which renders near the left edge of
	// the row. A name would be truncated away entirely in a narrow pane and
	// the test would be measuring its own marker rather than the layout.
	const marker = "ZZfirstZZ"
	sizes := [][2]int{{60, 20}, {80, 24}, {100, 30}, {120, 36}, {160, 44}, {200, 50}}

	for _, size := range sizes {
		model, _ := loadedModelWithDialer(t, &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()})
		model.width, model.height = size[0], size[1]
		model.local.entries = []domain.Entry{{Name: "first", Mode: marker}, {Name: "second"}, {Name: "third"}}
		model.local.cursor, model.local.offset = 0, 0

		lines := strings.Split(model.View(), "\n")
		row := -1
		for index, line := range lines {
			if strings.Contains(ansi.Strip(line), marker) {
				row = index
				break
			}
		}
		if row != firstFileRow {
			t.Fatalf("%dx%d: first entry drawn on row %d, but firstFileRow is %d — clicks would be off by %d",
				size[0], size[1], row, firstFileRow, row-firstFileRow)
		}

		// A wrap anywhere in the chrome pushes the status bar off the bottom,
		// so its presence on the last row is a second check on the same thing.
		// The hint is truncated at narrow widths, so match its opening words.
		if last := ansi.Strip(lines[len(lines)-1]); !strings.Contains(last, "tab pane") {
			t.Fatalf("%dx%d: status bar missing from the last row, got %q", size[0], size[1], last)
		}
	}
}

func TestMouseClickRespectsTheScrollOffset(t *testing.T) {
	model, _ := loadedModelWithDialer(t, &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()})
	model.width, model.height = 120, 36
	entries := make([]domain.Entry, 40)
	for i := range entries {
		entries[i] = domain.Entry{Name: string(rune('a' + i%26))}
	}
	model.local.entries = entries
	model.local.cursor, model.local.offset = 0, 7

	next, _ := model.updateMouse(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonLeft, X: 5, Y: firstFileRow + 3})
	model = next.(Model)

	if want := 7 + 3; model.local.cursor != want {
		t.Fatalf("click three rows into a pane scrolled to %d selected %d, want %d", 7, model.local.cursor, want)
	}
}

func TestConnectFormTypesQInTextFieldsInsteadOfCancelling(t *testing.T) {
	model := droppedModel(t)
	model.openConnectForm()
	model.connectField = connectFieldName
	updated, _ := model.updateKey(runes("q"))
	got := updated.(Model)
	if got.overlay != overlayConnect {
		t.Fatal("q in a text field closed the connect form")
	}
	if !strings.Contains(got.connectForm.name, "q") {
		t.Fatalf("q was not typed into the name field: %q", got.connectForm.name)
	}
}

func TestPastedLineBreaksNeverReachConnectFormFields(t *testing.T) {
	model := droppedModel(t)
	model.openConnectForm()
	model.connectField = connectFieldPassword
	model.connectForm.auth = authIndex("password")
	paste := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("hunter2\r\n"), Paste: true}
	updated, _ := model.updateKey(paste)
	if got := updated.(Model).connectForm.password; got != "hunter2" {
		t.Fatalf("pasted password = %q, want the line break stripped", got)
	}
}
