package ui

import (
	"cmp"
	"fmt"
	"math"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"

	"tideftp/internal/domain"
)

// filterGlobMeta are the characters that make a filter query a glob rather
// than a plain substring match.
const filterGlobMeta = "*?["

// isGlobQuery reports whether query is matched as a glob pattern rather than
// fuzzily.
func isGlobQuery(query string) bool {
	return strings.ContainsAny(query, filterGlobMeta)
}

// matchFilter reports whether name passes query, and how well. An empty
// query matches everything, and the parent entry ".." always passes so a
// filtered listing can still be walked out of. A query containing glob
// metacharacters is matched with path.Match, case-insensitively (falling
// back to a fuzzy match if it is not a valid pattern), and scores 0 so the
// listing keeps its sort order. Anything else is a fuzzy match (see
// fuzzyMatch), and the score ranks the survivors.
func matchFilter(name, query string) (score int, ok bool) {
	query = strings.TrimSpace(query)
	if query == "" || name == parentEntryName {
		return 0, true
	}
	if isGlobQuery(query) {
		if ok, err := path.Match(strings.ToLower(query), strings.ToLower(name)); err == nil {
			return 0, ok
		}
	}
	score, _, ok = fuzzyMatch(name, query)
	return score, ok
}

// applyFilter recomputes entries from allEntries against the current filter
// query, then clamps the cursor and scroll offset back into range. With a
// fuzzy query the survivors are ordered best match first (ties keep the
// sort order, shorter names ahead), with ".." pinned on top; clearing the
// query restores the sorted listing because allEntries is never reordered.
func (p *filePane) applyFilter(visible int) {
	if p.allEntries == nil {
		p.allEntries = p.entries
	}
	query := strings.TrimSpace(p.filter)
	if query == "" {
		p.entries = p.allEntries
		p.clamp(visible)
		return
	}
	type hit struct {
		entry domain.Entry
		score int
	}
	hits := make([]hit, 0, len(p.allEntries))
	for _, entry := range p.allEntries {
		score, ok := matchFilter(entry.Name, query)
		if !ok {
			continue
		}
		if entry.Name == parentEntryName {
			score = math.MaxInt
		}
		hits = append(hits, hit{entry, score})
	}
	if !isGlobQuery(query) {
		slices.SortStableFunc(hits, func(a, b hit) int {
			if a.score != b.score {
				return cmp.Compare(b.score, a.score)
			}
			return cmp.Compare(utf8.RuneCountInString(a.entry.Name), utf8.RuneCountInString(b.entry.Name))
		})
	}
	filtered := make([]domain.Entry, len(hits))
	for i, h := range hits {
		filtered[i] = h.entry
	}
	p.entries = filtered
	p.clamp(visible)
}

// editedFilter applies a query the user just changed and puts the cursor on
// the best match, so enter opens it without a trip down the list. A query
// edited down to nothing leaves the cursor where it was.
func (p *filePane) editedFilter(visible int) {
	p.applyFilter(visible)
	if strings.TrimSpace(p.filter) == "" {
		return
	}
	p.cursor, p.offset = 0, 0
	if len(p.entries) > 1 && isParentDirEntry(p.entries[0]) {
		p.cursor = 1
	}
	p.clamp(visible)
}

// matchPositions is the rune indexes of name a fuzzy filter matched, for
// highlighting. It is nil when there is no fuzzy query or name misses it.
func (p filePane) matchPositions(name string) []int {
	query := strings.TrimSpace(p.filter)
	if query == "" || isGlobQuery(query) || name == parentEntryName {
		return nil
	}
	_, positions, ok := fuzzyMatch(name, query)
	if !ok {
		return nil
	}
	return positions
}

// clearFilter drops the query and the input, restoring the full listing.
func (p *filePane) clearFilter(visible int) {
	p.filter, p.filtering = "", false
	if p.allEntries != nil {
		p.entries = p.allEntries
	}
	p.clamp(visible)
}

// filterActive reports whether the pane is showing a filtered listing or is
// in the middle of typing a query.
func (p filePane) filterActive() bool {
	return p.filtering || strings.TrimSpace(p.filter) != ""
}

// filterCounts is how many real entries the filter shows out of how many
// the directory holds, both excluding the "..' parent row.
func (p filePane) filterCounts() (shown, total int) {
	shown, total = len(p.entries), len(p.allEntries)
	if total == 0 {
		total = shown
	}
	for _, entry := range p.entries {
		if isParentDirEntry(entry) {
			shown--
			break
		}
	}
	for _, entry := range p.allEntries {
		if isParentDirEntry(entry) {
			total--
			break
		}
	}
	return shown, total
}

// handleFilterKey feeds keys to the focused pane's live filter input while
// it is open. Typing edits the query and the listing narrows on every
// keystroke; esc cancels and restores the full listing; enter, tab, and
// shift+tab accept it (leaving it applied) and resume normal keys; the
// arrow keys still move the cursor through the narrowed rows so a match can
// be acted on straight away.
func (m *Model) handleFilterKey(msg tea.KeyMsg) tea.Cmd {
	pane := m.focusedFilePane()
	if pane == nil {
		return nil
	}
	visible := m.filePaneVisibleRows()
	switch msg.String() {
	case "esc":
		pane.clearFilter(visible)
		m.setStatus("filter cleared")
	case "enter":
		if strings.TrimSpace(pane.filter) == "" {
			pane.clearFilter(visible)
			m.setStatus("filter cleared")
			return nil
		}
		pane.filtering = false
		shown, total := pane.filterCounts()
		m.setStatus(fmt.Sprintf("filter %q — %d of %d", strings.TrimSpace(pane.filter), shown, total))
	case "tab":
		pane.filtering = false
		m.focus = (m.focus + 1) % 3
	case "shift+tab":
		pane.filtering = false
		m.focus = (m.focus + 2) % 3
	case "up", "ctrl+p":
		pane.cursor--
		pane.clamp(visible)
	case "down", "ctrl+n":
		pane.cursor++
		pane.clamp(visible)
	case "pgup":
		pane.cursor -= visible
		pane.clamp(visible)
	case "pgdown":
		pane.cursor += visible
		pane.clamp(visible)
	case "backspace":
		runes := []rune(pane.filter)
		if len(runes) > 0 {
			pane.filter = string(runes[:len(runes)-1])
			pane.editedFilter(visible)
		}
	case "ctrl+u":
		pane.filter = ""
		pane.editedFilter(visible)
	default:
		if text := inputText(msg.Runes); text != "" {
			pane.filter += text
			pane.editedFilter(visible)
		}
	}
	return nil
}
