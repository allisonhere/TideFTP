package ui

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"tideftp/internal/domain"
	"tideftp/internal/fakefs"
	"tideftp/internal/session"
	"tideftp/internal/update"
)

// updateGolden regenerates every golden file instead of comparing against
// it. Review the diff before committing: `go test ./internal/ui/... -run
// TestGolden -update`.
var updateGolden = flag.Bool("update", false, "update golden files")

// assertGolden compares got against testdata/<name>.golden, ANSI stripped
// so the file stays plain, readable text that doesn't churn across themes
// or terminal color profiles.
func assertGolden(t *testing.T, name, got string) {
	t.Helper()
	got = trimGoldenLinePadding(got)
	path := filepath.Join("testdata", name+".golden")
	if *updateGolden {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatalf("mkdir testdata: %v", err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatalf("write golden %s: %v", path, err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden %s: %v (run `go test ./internal/ui/... -run %s -update` to create it)", path, err, t.Name())
	}
	wantText := trimGoldenLinePadding(string(want))
	if got != wantText {
		t.Errorf("%s does not match %s — run `go test ./internal/ui/... -run %s -update` to review and accept the change\n\n--- got ---\n%s\n--- want ---\n%s",
			t.Name(), path, t.Name(), got, wantText)
	}
}

func trimGoldenLinePadding(value string) string {
	lines := strings.Split(value, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " \t")
	}
	return strings.Join(lines, "\n")
}

// goldenModel builds a fully deterministic connected model: fixed local and
// remote entries (a real fakefs/localfs listing carries a wall-clock
// "Modified" time that would make the rendered date column, and so every
// golden file, drift day to day) and a fixed mix of transfer states.
func goldenModel(t *testing.T) Model {
	t.Helper()
	model, _ := loadedModelWithDialer(t, &stubDialer{fs: fakefs.NewRemote(), engine: newScriptedEngine()})
	model.width, model.height = 100, 30

	fixed := time.Date(2026, 1, 15, 9, 30, 0, 0, time.UTC)
	model.local.path = "/home/allie/projects"
	model.local.entries = []domain.Entry{
		{Name: "assets", Kind: domain.EntryDir, Mode: "drwxr-xr-x", Modified: fixed},
		{Name: "README.md", Kind: domain.EntryFile, Size: 2048, Mode: "-rw-r--r--", Modified: fixed},
		{Name: "main.go", Kind: domain.EntryFile, Size: 4096, Mode: "-rw-r--r--", Modified: fixed},
	}
	model.local.cursor, model.local.offset = 0, 0

	model.remote.path = "/public_html"
	model.remote.entries = []domain.Entry{
		{Name: "uploads", Kind: domain.EntryDir, Mode: "drwxr-xr-x", Modified: fixed},
		{Name: "index.html", Kind: domain.EntryFile, Size: 8192, Mode: "-rw-r--r--", Modified: fixed},
	}
	model.remote.cursor, model.remote.offset = 0, 0

	model.transfers = []domain.Transfer{
		{ID: 1, Direction: domain.Upload, Source: "/home/allie/projects/main.go", Destination: "/public_html/main.go", BytesTotal: 4096, BytesDone: 2048, Status: domain.Active, Message: "transferring"},
		{ID: 2, Direction: domain.Download, Source: "/public_html/index.html", Destination: "/home/allie/projects/index.html", BytesTotal: 8192, Status: domain.Queued, Message: "queued"},
	}
	return model
}

func TestGoldenMainScreen(t *testing.T) {
	model := goldenModel(t)
	assertGolden(t, "main_screen", ansi.Strip(model.View()))
}

func TestGoldenHelpOverlay(t *testing.T) {
	model := goldenModel(t)
	model.overlay = overlayHelp
	assertGolden(t, "help_overlay", ansi.Strip(model.View()))
}

func TestGoldenFilteredPane(t *testing.T) {
	model := goldenModel(t)
	model.focus = focusLocal
	model.local.allEntries = model.local.entries
	model.local.filter = "md"
	model.local.filtering = true
	model.local.applyFilter(model.filePaneVisibleRows())
	assertGolden(t, "filtered_pane", ansi.Strip(model.View()))
}

func TestGoldenSortedPane(t *testing.T) {
	model := goldenModel(t)
	model.focus = focusLocal
	model.local.sortKey = sortBySize
	model.local.sortDesc = true
	model.local.allEntries = model.local.entries
	model.local.resort(model.filePaneVisibleRows())
	assertGolden(t, "sorted_pane", ansi.Strip(model.View()))
}

func TestGoldenChmodOverlay(t *testing.T) {
	model := goldenModel(t)
	model.focus = focusRemote
	model.overlay = overlayFileAction
	model.fileAction = &fileActionPrompt{
		kind:    fileActionChmod,
		pane:    paneRemote,
		text:    "640",
		cursor:  3,
		oldName: "index.html",
		entries: []domain.Entry{{Name: "index.html", Kind: domain.EntryFile, Mode: "-rw-r--r--"}},
	}
	assertGolden(t, "chmod_overlay", ansi.Strip(model.View()))
}

func TestGoldenConnectFormOverlay(t *testing.T) {
	model := goldenModel(t)
	model = openEditor(t, model, testTarget)
	assertGolden(t, "connect_form_overlay", ansi.Strip(model.View()))
}

func TestGoldenConnectionsOverlay(t *testing.T) {
	model := goldenModel(t)
	model.profiles = []session.Target{
		{Name: "prod web", Protocol: "sftp", Host: "web1.example.com", Port: 22, User: "deploy", StartPath: "/srv/www"},
		{Name: "backups", Protocol: "ftp", Host: "nas.local", Port: 21, User: "bob", StartPath: "/"},
	}
	model = press(t, model, runes("c"))
	assertGolden(t, "connections_overlay", ansi.Strip(model.View()))
}

func TestGoldenSettingsOverlay(t *testing.T) {
	model := goldenModel(t)
	model.overlay = overlaySettings
	model.settingsCursor = 0
	// Pin the Editor row: its "auto (…)" label is whatever this machine has.
	model.editorSetting = "vi"
	assertGolden(t, "settings_overlay", ansi.Strip(model.View()))
}

func TestGoldenPreviewOverlay(t *testing.T) {
	model := goldenModel(t)
	model.overlay = overlayPreview
	body := []byte("# Deploy notes\n\n- push the build\n- restart the service\n- tail the log\n")
	preview := newPreviewState("deploy-notes.md", "/releases/deploy-notes.md", int64(len(body)), body, false)
	model.preview = &preview
	assertGolden(t, "preview_overlay", ansi.Strip(model.View()))
}

func TestGoldenPreviewOverlayHex(t *testing.T) {
	model := goldenModel(t)
	model.overlay = overlayPreview
	body := []byte{0x7f, 'E', 'L', 'F', 0x02, 0x01, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x00, 0x02, 0x00, 0x3e, 0x00, 0x01, 0x00, 0x00, 0x00}
	preview := newPreviewState("tideftp", "/releases/2026-08-ship/tideftp", 6812440, body, true)
	model.preview = &preview
	assertGolden(t, "preview_overlay_hex", ansi.Strip(model.View()))
}

func TestGoldenConflictOverlay(t *testing.T) {
	model := goldenModel(t)
	model.overlay = overlayConflict
	entry := domain.Entry{Name: "index.html", Size: 8192}
	model.preflight = &preflightScan{
		direction: domain.Upload,
		files:     []preflightFile{{src: "/home/allie/projects/index.html", dst: "/public_html/index.html", name: "index.html", size: 8192, conflict: &entry}},
		cursor:    int(conflictOverwrite),
	}
	assertGolden(t, "conflict_overlay", ansi.Strip(model.View()))
}

func TestGoldenHostKeyOverlay(t *testing.T) {
	model := goldenModel(t)
	model.overlay = overlayHostKey
	model.hostKeyPrompt = &hostKeyPrompt{
		target: testTarget,
		err: &session.UntrustedHostKeyError{
			Address:     testTarget.Address(),
			Algorithm:   "ssh-ed25519",
			Fingerprint: "SHA256:AAAAC3NzaC1lZDI1NTE5AAAAIExampleFingerprintOnly",
		},
	}
	assertGolden(t, "host_key_overlay", ansi.Strip(model.View()))
}

func TestGoldenStatsTab(t *testing.T) {
	model := goldenModel(t)
	model.bottomTab = tabStats
	fixed := time.Date(2026, 1, 15, 9, 30, 0, 0, time.UTC)
	model.transfers = []domain.Transfer{
		{ID: 1, Status: domain.Active, BytesDone: 2048, BytesTotal: 4096, Protocol: "sftp"},
		{ID: 2, Status: domain.Queued, BytesTotal: 8192, Protocol: "sftp"},
		{ID: 3, Status: domain.Done, BytesDone: 100000, BytesTotal: 100000, StartedAt: fixed, FinishedAt: fixed.Add(10 * time.Second), Protocol: "sftp"},
		{ID: 4, Status: domain.Done, BytesDone: 50000, BytesTotal: 50000, StartedAt: fixed, FinishedAt: fixed.Add(5 * time.Second), Protocol: "ftp"},
		{ID: 5, Status: domain.Failed, BytesDone: 512, BytesTotal: 20000, Protocol: "ftp"},
	}
	model.stats = model.computeStats()
	model.stats.currentThroughput = 4300000
	model.statsHistory = []int64{0, 100000, 500000, 2000000, 4300000, 3800000, 2100000, 900000, 200000, 0}
	assertGolden(t, "stats_tab", ansi.Strip(model.View()))
}

// TestGoldenStatsTabWithGraph covers the tab at a bottom-pane size tall
// enough to actually show renderThroughputGraph's output, not just the
// no-room-for-it fallback TestGoldenStatsTab exercises at the default
// split.
func TestGoldenStatsTabWithGraph(t *testing.T) {
	model := goldenModel(t)
	model.bottomTab = tabStats
	model.height = 46
	fixed := time.Date(2026, 1, 15, 9, 30, 0, 0, time.UTC)
	model.transfers = []domain.Transfer{
		{ID: 1, Status: domain.Active, BytesDone: 2048, BytesTotal: 4096, Protocol: "sftp"},
		{ID: 2, Status: domain.Done, BytesDone: 100000, BytesTotal: 100000, StartedAt: fixed, FinishedAt: fixed.Add(10 * time.Second), Protocol: "sftp"},
		{ID: 3, Status: domain.Failed, BytesDone: 512, BytesTotal: 20000, Protocol: "ftp"},
	}
	model.stats = model.computeStats()
	model.stats.currentThroughput = 4300000
	model.statsHistory = []int64{0, 100000, 500000, 2000000, 4300000, 3800000, 2100000, 900000, 200000, 0}
	assertGolden(t, "stats_tab_with_graph", ansi.Strip(model.View()))
}

func TestGoldenQueueProgressMeter(t *testing.T) {
	model := goldenModel(t)
	model.focus = focusQueue
	model.bottomTab = tabQueue
	model.transfers = []domain.Transfer{
		{ID: 1, Direction: domain.Upload, Source: "/home/allie/projects/assets/logo.svg", Destination: "/public_html/assets/logo.svg", BytesDone: 75, BytesTotal: 100, Status: domain.Active, Message: "transferring"},
		{ID: 2, Direction: domain.Download, Source: "/public_html/releases/app.tar.gz", Destination: "/home/allie/Downloads/app.tar.gz", BytesDone: 25, BytesTotal: 100, Status: domain.Active, Message: "transferring"},
		{ID: 3, Direction: domain.Upload, Source: "/home/allie/projects/assets/video.mp4", Destination: "/public_html/assets/video.mp4", BytesTotal: 200, Status: domain.Queued, Message: "queued"},
	}
	assertGolden(t, "queue_progress_meter", ansi.Strip(model.View()))
}

func TestGoldenPreflightOverlay(t *testing.T) {
	model := goldenModel(t)
	model.overlay = overlayPreflight
	model.preflight = &preflightScan{
		direction:  domain.Download,
		files:      make([]preflightFile, 8),
		folders:    3,
		totalBytes: 4447702,
	}
	assertGolden(t, "preflight_overlay", ansi.Strip(model.View()))
}

func TestGoldenScanningOverlay(t *testing.T) {
	model := goldenModel(t)
	model.overlay = overlayScanning
	model.scanActivity = &scanActivity{
		title:     "Preparing upload",
		phase:     "Checking destination conflicts",
		startedAt: time.Now(),
		frame:     3,
		files:     1248,
		folders:   67,
		bytes:     1700000000,
		current:   "/home/allie/projects/site/assets/hero-images/summer-launch/banner-final.webp",
	}
	assertGolden(t, "scanning_overlay", ansi.Strip(model.View()))
}

func TestGoldenTransferLabOverlay(t *testing.T) {
	model := goldenModel(t)
	model.transferLab = true
	model.overlay = overlayTransferLab
	assertGolden(t, "transfer_lab_overlay", ansi.Strip(model.View()))
}

func TestGoldenSyncOverlay(t *testing.T) {
	model := goldenModel(t)
	model.overlay = overlaySync
	overwrite := conflictOverwrite
	model.sync = &syncPlan{
		direction: domain.Upload,
		srcRoot:   "/home/allie/projects/site",
		dstRoot:   "/public_html/site",
		copies: []preflightFile{
			{name: "index.html", size: 8192},
			{name: "app.js", size: 40000, conflict: &domain.Entry{Name: "app.js", Size: 39000}, resolution: &overwrite},
		},
		updates:    1,
		identical:  118,
		totalBytes: 48192,
		prunePaths: []prunePath{
			{path: "/public_html/site/old.css", name: "old.css"},
			{path: "/public_html/site/legacy", name: "legacy", isDir: true},
		},
		pruneBytes: 5120,
	}
	assertGolden(t, "sync_overlay", ansi.Strip(model.View()))
}

// goldenUpdateAvailable pins a model that has just been told a newer release
// exists, with no network involved.
func goldenUpdateAvailable(t *testing.T) Model {
	t.Helper()
	model := goldenModel(t)
	model.version = "v0.2.1"
	model.update = updateProgress{
		state:   updateAvailable,
		checked: true,
		latest: update.ReleaseInfo{
			Version: "v0.3.0",
			Summary: "Mirror prune is safer, and cancelling a transfer no longer drops the session.",
		},
	}
	return model
}

func TestGoldenUpdateOverlay(t *testing.T) {
	model := goldenUpdateAvailable(t)
	model.overlay = overlayUpdate
	// goldenModel ships an active and a queued transfer; drop them so this
	// golden shows the plain confirm and the busy one below is a real
	// contrast rather than a duplicate.
	model.transfers = nil
	assertGolden(t, "update_overlay", ansi.Strip(model.View()))
}

// The busy-queue warning is the one thing this overlay does that TideMail's
// does not, so it gets its own golden rather than riding on the plain one.
func TestGoldenUpdateOverlayWithTransfersRunning(t *testing.T) {
	model := goldenUpdateAvailable(t)
	model.overlay = overlayUpdate
	assertGolden(t, "update_overlay_busy", ansi.Strip(model.View()))
}

// The topbar notice has to be visible without opening anything, and must not
// push the topbar onto a second row.
func TestGoldenTopbarUpdateNotice(t *testing.T) {
	model := goldenUpdateAvailable(t)
	assertGolden(t, "topbar_update_notice", ansi.Strip(model.View()))
}

func TestGoldenSettingsOverlayUpdateAvailable(t *testing.T) {
	model := goldenUpdateAvailable(t)
	model.overlay = overlaySettings
	model.settingsCursor = 0
	model.editorSetting = "vi"
	assertGolden(t, "settings_overlay_update_available", ansi.Strip(model.View()))
}

// The progress bar is the one part of this flow with no text to describe it,
// so it gets a golden of its own.
func TestGoldenUpdateOverlayInProgress(t *testing.T) {
	model := goldenUpdateAvailable(t)
	model.overlay = overlayUpdate
	model.transfers = nil
	model.update.state = updateInstalling
	model.update.percent = 45
	assertGolden(t, "update_overlay_progress", ansi.Strip(model.View()))
}

func TestGoldenDeleteConfirmOverlay(t *testing.T) {
	model := goldenModel(t)
	model.focus = focusRemote
	model.overlay = overlayFileAction
	model.fileAction = &fileActionPrompt{
		kind:    fileActionDelete,
		pane:    paneRemote,
		entries: []domain.Entry{{Name: "uploads", Kind: domain.EntryDir, Mode: "drwxr-xr-x"}},
		scan:    &deleteScan{files: 3910, folders: 212, bytes: 4509715660},
	}
	assertGolden(t, "delete_confirm_overlay", ansi.Strip(model.View()))
}

// TestGoldenRecoveryPanel snapshots the post-reconnect review panel with all
// four outcomes present: the safe batch, the decisions, and the rows recovery
// leaves in Failed.
func TestGoldenRecoveryPanel(t *testing.T) {
	model := goldenModel(t)
	model.width, model.height = 100, 30
	model.overlay = overlayRecovery
	model.recoverySummary = &recoverySummary{
		partial: []recoveryRetry{
			{originalID: 1, direction: domain.Upload, source: "/home/allie/projects/site/big.iso", destination: "/public_html/site/big.iso", size: 2000000, offset: 512000, protocol: "sftp"},
		},
		missing: []recoveryRetry{
			{originalID: 2, direction: domain.Upload, source: "/home/allie/projects/site/app.tar.gz", destination: "/public_html/site/app.tar.gz", size: 900000, protocol: "sftp"},
		},
		mismatched:  map[int]string{3: "partial could not be verified; retry with R"},
		unreachable: map[int]string{4: "could not inspect destination; retry with R"},
	}
	// The panel is the only thing on screen worth comparing, so give it
	// several of each category rather than a single row.
	for i := 0; i < 71; i++ {
		model.recoverySummary.partial = append(model.recoverySummary.partial, recoveryRetry{originalID: 100 + i})
	}
	for i := 0; i < 17; i++ {
		model.recoverySummary.missing = append(model.recoverySummary.missing, recoveryRetry{originalID: 200 + i})
	}
	for i := 0; i < 6; i++ {
		model.recoverySummary.mismatched[300+i] = "partial could not be verified; retry with R"
	}
	for i := 0; i < 2; i++ {
		model.recoverySummary.unreachable[400+i] = "could not inspect destination; retry with R"
	}
	assertGolden(t, "recovery_panel", ansi.Strip(model.View()))
}

// A fixed frame and start time, so the spinner and the elapsed clock cannot
// drift the file from run to run.
func TestGoldenDeleteProgressRow(t *testing.T) {
	model := goldenModel(t)
	model.focus = focusQueue
	model.deleteJob = &deleteJob{
		pane:      paneRemote,
		label:     "uploads",
		total:     3910,
		done:      1248,
		current:   "/public_html/uploads/2019/raw/IMG_4471.CR2",
		startedAt: time.Date(2026, 1, 15, 9, 30, 0, 0, time.UTC),
		frame:     3,
		cancel:    func() {},
	}
	assertGolden(t, "delete_progress_row", ansi.Strip(model.View()))
}

// splitGoldenModel is goldenModel on a terminal wide and tall enough for the
// two-column connection manager.
func splitGoldenModel(t *testing.T) Model {
	t.Helper()
	model := goldenModel(t)
	model.width, model.height = 130, 40
	model.profiles = []session.Target{
		{ID: "web", Name: "prod web", Protocol: "sftp", Host: "web1.example.com", Port: 22, User: "deploy", StartPath: "/srv/www", LastUsed: time.Now().Add(-3 * time.Hour).Unix(), Bookmarks: []string{"/var/log"}},
		{ID: "nas", Name: "backups", Protocol: "ftps", Host: "nas.local", User: "bob", FTPSCAFile: "/etc/ssl/nas.pem"},
	}
	return model
}

func TestGoldenConnectionsSplit(t *testing.T) {
	model := splitGoldenModel(t)
	model = press(t, model, runes("c"))
	assertGolden(t, "connections_split", ansi.Strip(model.View()))
}

func TestGoldenConnectionEditorSplit(t *testing.T) {
	model := splitGoldenModel(t)
	model = press(t, model, runes("c"))
	model = press(t, model, tea.KeyMsg{Type: tea.KeyDown})
	model = press(t, model, tea.KeyMsg{Type: tea.KeyCtrlE})
	assertGolden(t, "connection_editor_split", ansi.Strip(model.View()))
}

// Below splitMinWidth the manager falls back to a single column.
func TestGoldenConnectionsNarrow(t *testing.T) {
	model := splitGoldenModel(t)
	model.width = 90
	model = press(t, model, runes("c"))
	assertGolden(t, "connections_narrow", ansi.Strip(model.View()))
}
