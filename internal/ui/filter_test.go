package ui

import (
	"slices"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"tideftp/internal/domain"
)

// paneEntryNames is the visible entry names in a pane, in order.
// paneEntryNames lists the pane's rows, leaving out the always-present ".."
// row so tests can assert on real entries.
func paneEntryNames(p filePane) []string {
	names := make([]string, 0, len(p.entries))
	for _, e := range p.entries {
		if isParentDirEntry(e) {
			continue
		}
		names = append(names, e.Name)
	}
	return names
}

// filteredRemote returns a model connected with the remote pane focused and
// sitting in /public_html, where the fake tree holds assets/, uploads/,
// index.html, app.css, and robots.txt.
func filteredRemote(t *testing.T) Model {
	t.Helper()
	model := loadedModel(t, newScriptedEngine())
	model.focus = focusRemote
	model = settle(t, model, model.navigateTo(paneRemote, "/public_html"))
	if len(model.remote.entries) != 6 {
		t.Fatalf("setup: /public_html has %d entries, want 6 (5 plus the parent row)", len(model.remote.entries))
	}
	return model
}

func TestFilterNarrowsBySubstring(t *testing.T) {
	model := filteredRemote(t)

	model = press(t, model, runes("/"))
	if !model.remote.filtering {
		t.Fatalf("'/' did not open the filter input")
	}
	model = press(t, model, runes("css"))

	if got := model.remote.filter; got != "css" {
		t.Fatalf("filter query = %q, want %q", got, "css")
	}
	names := paneEntryNames(model.remote)
	if len(names) != 1 || names[0] != "app.css" {
		t.Fatalf("filtered entries = %v, want [app.css]", names)
	}
	if len(model.remote.allEntries) != 6 {
		t.Fatalf("allEntries = %d, want the full 6 kept behind the filter", len(model.remote.allEntries))
	}
}

func TestFilterMatchesGlobWhenQueryHasMeta(t *testing.T) {
	model := filteredRemote(t)

	model = press(t, model, runes("/"))
	model = press(t, model, runes("*.txt"))

	names := paneEntryNames(model.remote)
	if len(names) != 1 || names[0] != "robots.txt" {
		t.Fatalf("glob '*.txt' matched %v, want [robots.txt]", names)
	}
}

func TestFilterKeystrokesDoNotFireBindings(t *testing.T) {
	model := filteredRemote(t)
	engine := model.engine.(*scriptedEngine)

	model = press(t, model, runes("/"))
	model = press(t, model, runes("u")) // 'u' is the upload binding

	if model.remote.filter != "u" {
		t.Fatalf("filter query = %q, want the literal %q", model.remote.filter, "u")
	}
	if len(engine.started) != 0 {
		t.Fatalf("typing into the filter queued %d transfer(s)", len(engine.started))
	}
}

// TestCommandPaletteOpensFromOpenFilter carves out the one global chord a
// filter input must not swallow. Every printable key belongs to the query,
// but ctrl+k is not text, and the palette is the reliable way out of a
// key-capturing input.
func TestCommandPaletteOpensFromOpenFilter(t *testing.T) {
	model := filteredRemote(t)
	model = press(t, model, runes("/"))
	model = press(t, model, runes("css"))

	model = press(t, model, tea.KeyMsg{Type: tea.KeyCtrlK})

	if model.overlay != overlayCommandPalette {
		t.Fatalf("ctrl+k with a filter open left overlay=%v, want the command palette", model.overlay)
	}
	if model.remote.filter != "css" {
		t.Fatalf("ctrl+k typed into the filter: query = %q", model.remote.filter)
	}
}

// TestFilterInputClosesOnDisconnect guards against a reconnect stranding the
// UI in a key-capturing state: a live filter input would otherwise keep
// eating every command the user pressed after the connection came back.
func TestFilterInputClosesOnDisconnect(t *testing.T) {
	model := filteredRemote(t)
	model = press(t, model, runes("/"))
	model = press(t, model, runes("css"))

	model = dropped(model, "connection reset by peer")

	if model.remote.filtering {
		t.Fatal("a live filter input survived the drop and would keep swallowing keys")
	}
	if model.remote.filter != "css" {
		t.Fatalf("disconnect dropped the applied filter: query = %q", model.remote.filter)
	}
}

func TestFilterEnterAcceptsAndKeepsIt(t *testing.T) {
	model := filteredRemote(t)

	model = press(t, model, runes("/"))
	model = press(t, model, runes("asset"))
	model = press(t, model, tea.KeyMsg{Type: tea.KeyEnter})

	if model.remote.filtering {
		t.Fatalf("enter did not close the filter input")
	}
	if model.remote.filter != "asset" {
		t.Fatalf("enter dropped the filter: query = %q", model.remote.filter)
	}
	if names := paneEntryNames(model.remote); len(names) != 1 || names[0] != "assets" {
		t.Fatalf("accepted filter shows %v, want [assets]", names)
	}
}

func TestFilterEscClearsAndRestores(t *testing.T) {
	model := filteredRemote(t)

	model = press(t, model, runes("/"))
	model = press(t, model, runes("asset"))
	model = press(t, model, tea.KeyMsg{Type: tea.KeyEnter})
	model = press(t, model, tea.KeyMsg{Type: tea.KeyEsc})

	if model.remote.filterActive() {
		t.Fatalf("esc left the filter active: %+v", model.remote.filter)
	}
	if len(model.remote.entries) != 6 {
		t.Fatalf("esc restored %d entries, want the full 5", len(model.remote.entries))
	}
}

func TestFilterEmptyEnterClearsIt(t *testing.T) {
	model := filteredRemote(t)

	model = press(t, model, runes("/"))
	model = press(t, model, tea.KeyMsg{Type: tea.KeyEnter})

	if model.remote.filterActive() {
		t.Fatalf("accepting an empty query left the filter active")
	}
}

func TestFilterClearedWhenPaneNavigates(t *testing.T) {
	model := filteredRemote(t)

	model = press(t, model, runes("/"))
	model = press(t, model, runes("asset"))
	model = press(t, model, tea.KeyMsg{Type: tea.KeyEnter})

	// The cursor is on "assets" (the only match); Enter opens it.
	model = press(t, model, tea.KeyMsg{Type: tea.KeyEnter})

	if model.remote.path != "/public_html/assets" {
		t.Fatalf("did not walk into the match: path = %q", model.remote.path)
	}
	if model.remote.filterActive() {
		t.Fatalf("filter survived a directory change: %q", model.remote.filter)
	}
}

func TestFilterSurvivesRefresh(t *testing.T) {
	model := filteredRemote(t)

	model = press(t, model, runes("/"))
	model = press(t, model, runes("css"))
	model = press(t, model, tea.KeyMsg{Type: tea.KeyEnter})
	model = press(t, model, runes("r")) // refresh

	if model.remote.filter != "css" {
		t.Fatalf("refresh dropped the filter: query = %q", model.remote.filter)
	}
	if names := paneEntryNames(model.remote); len(names) != 1 || names[0] != "app.css" {
		t.Fatalf("filter not reapplied after refresh: %v", names)
	}
}

func TestFilterAlwaysKeepsParentEntry(t *testing.T) {
	model := loadedModel(t, newScriptedEngine())
	model.focus = focusLocal
	if len(model.local.entries) == 0 || model.local.entries[0].Name != parentEntryName {
		t.Fatalf("setup: local pane has no %q row", parentEntryName)
	}

	model = press(t, model, runes("/"))
	model = press(t, model, runes("zzz-no-such-file"))

	if entries := model.local.entries; len(entries) != 1 || entries[0].Name != parentEntryName {
		t.Fatalf("a no-match filter left %+v, want just [%q]", entries, parentEntryName)
	}
}

func TestMatchFilter(t *testing.T) {
	cases := []struct {
		name, query string
		want        bool
	}{
		{"app.css", "css", true},
		{"app.css", "CSS", true},
		{"README.md", "css", false},
		{"robots.txt", "*.txt", true},
		{"robots.txt", "*.md", false},
		{"photo.JPG", "*.jpg", true},
		{"anything", "", true},
		{parentEntryName, "nomatch", true},
		{"a[b", "a[b", true},                          // invalid glob falls back to a plain match
		{"quarterly_report_final.xlsx", "qrf", true},  // fuzzy: scattered subsequence
		{"quarterly_report_final.xlsx", "frq", false}, // order matters
		{"app.css", "css app", true},                  // every term must match, in any order
		{"app.css", "css zip", false},
	}
	for _, c := range cases {
		if _, got := matchFilter(c.name, c.query); got != c.want {
			t.Errorf("matchFilter(%q, %q) = %v, want %v", c.name, c.query, got, c.want)
		}
	}
}

func TestFuzzyFilterRanksBestMatchFirstAndKeepsParent(t *testing.T) {
	pane := filePane{allEntries: []domain.Entry{
		{Name: parentEntryName, Kind: domain.EntryDir},
		{Name: "a_big_config_backup.tar"},
		{Name: "notes.txt"},
		{Name: "config.toml"},
		{Name: "misc-conf.old"},
	}}
	pane.filter = "conf"
	pane.editedFilter(20)

	var got []string
	for _, e := range pane.entries {
		got = append(got, e.Name)
	}
	want := []string{parentEntryName, "config.toml", "misc-conf.old", "a_big_config_backup.tar"}
	if !slices.Equal(got, want) {
		t.Fatalf("ranked entries = %v, want %v", got, want)
	}
	if pane.cursor != 1 {
		t.Fatalf("cursor = %d, want it on the best match (row 1, below %q)", pane.cursor, parentEntryName)
	}

	pane.clearFilter(20)
	if pane.entries[1].Name != "a_big_config_backup.tar" {
		t.Fatalf("clearing the filter left %q second, want the original order restored", pane.entries[1].Name)
	}
}

func TestGlobFilterKeepsSortOrder(t *testing.T) {
	pane := filePane{allEntries: []domain.Entry{{Name: "b.go"}, {Name: "a.go"}, {Name: "c.txt"}}, filter: "*.go"}
	pane.applyFilter(20)
	if len(pane.entries) != 2 || pane.entries[0].Name != "b.go" || pane.entries[1].Name != "a.go" {
		t.Fatalf("glob result = %+v, want [b.go a.go] in listing order", pane.entries)
	}
}

func TestMatchPositionsOnlyForFuzzyQueries(t *testing.T) {
	pane := filePane{filter: "ac"}
	if got := pane.matchPositions("app.css"); !slices.Equal(got, []int{0, 4}) {
		t.Fatalf("matchPositions = %v, want [0 4]", got)
	}
	pane.filter = "*.css"
	if got := pane.matchPositions("app.css"); got != nil {
		t.Fatalf("a glob query highlighted %v, want nothing", got)
	}
}

func TestFilterHintShowsQueryAndCount(t *testing.T) {
	pane := filePane{
		allEntries: []domain.Entry{{Name: "a.go"}, {Name: "b.go"}, {Name: "c.txt"}},
		filter:     "go",
		filtering:  true,
	}
	pane.applyFilter(20)
	hint := Model{}.paneHint(pane, "/some/path")
	if want := "filter: go_  2/3"; hint != want {
		t.Fatalf("paneHint = %q, want %q", hint, want)
	}
}
