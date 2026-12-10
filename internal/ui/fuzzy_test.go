package ui

import (
	"slices"
	"testing"
)

func TestFuzzyMatchPositions(t *testing.T) {
	cases := []struct {
		name, query string
		want        []int
	}{
		{"app.css", "css", []int{4, 5, 6}},
		{"app.css", "ac", []int{0, 4}},           // word start beats the earlier mid-word 'c'
		{"FooBarBaz.txt", "fbb", []int{0, 3, 6}}, // camelCase humps
		{"Ünïcode.txt", "ünï", []int{0, 1, 2}},   // runes, not bytes
		{"app.css", "css app", []int{0, 1, 2, 4, 5, 6}},
	}
	for _, c := range cases {
		_, got, ok := fuzzyMatch(c.name, c.query)
		if !ok || !slices.Equal(got, c.want) {
			t.Errorf("fuzzyMatch(%q, %q) = %v ok=%v, want %v", c.name, c.query, got, ok, c.want)
		}
	}
}

func TestFuzzyMatchRejectsNonSubsequences(t *testing.T) {
	for _, c := range [][2]string{{"app.css", "ssc"}, {"app.css", "x"}, {"ab", "abc"}} {
		if _, _, ok := fuzzyMatch(c[0], c[1]); ok {
			t.Errorf("fuzzyMatch(%q, %q) matched", c[0], c[1])
		}
	}
}

func TestFuzzyScoreOrdering(t *testing.T) {
	// Each pair: the first name must outrank the second for the query.
	cases := []struct{ query, better, worse string }{
		{"conf", "config.toml", "a_big_config_backup.tar"}, // prefix over mid-word
		{"conf", "config.toml", "c_o_n_f.txt"},             // contiguous over scattered
		{"rm", "readme.md", "farm.txt"},                    // word-start over buried
		{"log", "log.txt", "catalog.txt"},
	}
	for _, c := range cases {
		better, _, _ := fuzzyMatch(c.better, c.query)
		worse, _, _ := fuzzyMatch(c.worse, c.query)
		if better <= worse {
			t.Errorf("query %q: %q scored %d, %q scored %d; want the first to win", c.query, c.better, better, c.worse, worse)
		}
	}
}
