package ui

import (
	"slices"
	"strings"
	"unicode"
)

// Scores are small integers, tuned so that the usual intuitions about what
// should rank first fall out of simple addition: a prefix or word-start hit
// beats a mid-word one, a contiguous run beats a scattered one, and the
// fewer characters skipped between hits the better.
const (
	fuzzyBase        = 16 // every matched character
	fuzzyPrefix      = 10 // the match starts the name
	fuzzyBoundary    = 8  // the match starts a word (after . - _ space ...)
	fuzzyCamel       = 6  // the match is a lower→UPPER hump
	fuzzyConsecutive = 6  // the match directly follows the previous one
	fuzzyGapOpen     = 3  // one or more characters skipped
	fuzzyGapExtend   = 1  // each skipped character past the first

	fuzzyNone = -1 << 30 // "no match ends here"; far from overflow when added to
)

func fuzzyValid(score int) bool { return score > fuzzyNone/2 }

// fuzzyMatch matches query against name case-insensitively. The query is
// split on whitespace into terms, each of which must appear in name as a
// subsequence (so "app css" finds "app.css" and "css app" does too); the
// score is the sum of the terms' best alignments, higher meaning a tighter
// match. positions are the rune indexes in name that matched, ascending and
// without duplicates, for highlighting. An empty query matches everything
// with score 0.
func fuzzyMatch(name, query string) (score int, positions []int, ok bool) {
	terms := strings.Fields(query)
	if len(terms) == 0 {
		return 0, nil, true
	}
	// Most names fail most queries; reject those without allocating.
	for _, term := range terms {
		if !fuzzySubsequence(name, term) {
			return 0, nil, false
		}
	}
	runes := []rune(name)
	lower := make([]rune, len(runes))
	for i, r := range runes {
		lower[i] = unicode.ToLower(r)
	}
	bonus := fuzzyBonuses(runes)
	for _, term := range terms {
		termScore, termPositions := fuzzyAlign(lower, bonus, []rune(strings.ToLower(term)))
		score += termScore
		positions = append(positions, termPositions...)
	}
	if len(terms) > 1 {
		slices.Sort(positions)
		positions = slices.Compact(positions)
	}
	return score, positions, true
}

// fuzzySubsequence is the cheap greedy test that term's characters occur in
// name in order. It is exact: fuzzyAlign always finds an alignment when this
// reports true.
func fuzzySubsequence(name, term string) bool {
	want := []rune(strings.ToLower(term))
	next := 0
	for _, r := range name {
		if next < len(want) && unicode.ToLower(r) == want[next] {
			next++
		}
	}
	return next == len(want)
}

// fuzzyBonuses scores how good a place each rune is to start or continue a
// match from: the start of the name, the start of a word, or a camelCase
// hump.
func fuzzyBonuses(runes []rune) []int {
	bonus := make([]int, len(runes))
	for i, r := range runes {
		if i == 0 {
			bonus[i] = fuzzyPrefix
			continue
		}
		prev := runes[i-1]
		switch {
		case !unicode.IsLetter(prev) && !unicode.IsDigit(prev):
			bonus[i] = fuzzyBoundary
		case unicode.IsLower(prev) && unicode.IsUpper(r):
			bonus[i] = fuzzyCamel
		}
	}
	return bonus
}

// fuzzyAlign finds the best-scoring way to lay term (already lowercased)
// over lower, and returns the score and the rune index of each character.
// It must only be called when term is a subsequence of lower.
//
// matched[i][j] is the best score with term[i] placed at lower[j]. A
// character either directly follows the previous one (bonus) or follows a
// gap (penalty), and reach[i][j] is the best matched[i][l] for l <= j,
// decayed by the gap length, so the gap case is O(1) per cell.
func fuzzyAlign(lower []rune, bonus []int, term []rune) (int, []int) {
	n, m := len(lower), len(term)
	matched := make([][]int, m)
	reach := make([][]int, m)
	for i := range matched {
		matched[i] = make([]int, n)
		reach[i] = make([]int, n)
		for j := range n {
			matched[i][j] = fuzzyNone
			if lower[j] == term[i] {
				base := fuzzyBase + bonus[j]
				switch {
				case i == 0:
					matched[i][j] = base
				case j > 0:
					best := fuzzyNone
					if prev := matched[i-1][j-1]; fuzzyValid(prev) {
						best = prev + base + fuzzyConsecutive
					}
					if j >= 2 {
						if prev := reach[i-1][j-2]; fuzzyValid(prev) {
							best = max(best, prev-fuzzyGapOpen+base)
						}
					}
					matched[i][j] = best
				}
			}
			reach[i][j] = matched[i][j]
			if j > 0 && fuzzyValid(reach[i][j-1]) {
				reach[i][j] = max(reach[i][j], reach[i][j-1]-fuzzyGapExtend)
			}
		}
	}

	end, best := 0, fuzzyNone
	for j, score := range matched[m-1] {
		if score > best {
			end, best = j, score
		}
	}

	positions := make([]int, m)
	positions[m-1] = end
	for i := m - 1; i > 0; i-- {
		j := positions[i]
		base := fuzzyBase + bonus[j]
		if prev := matched[i-1][j-1]; fuzzyValid(prev) && prev+base+fuzzyConsecutive == matched[i][j] {
			positions[i-1] = j - 1
			continue
		}
		// Came across a gap: the previous character is the l whose score,
		// decayed over the skipped characters, is what reach recorded.
		target := reach[i-1][j-2]
		for l := j - 2; l >= 0; l-- {
			if prev := matched[i-1][l]; fuzzyValid(prev) && prev-(j-2-l)*fuzzyGapExtend == target {
				positions[i-1] = l
				break
			}
		}
	}
	return best, positions
}
