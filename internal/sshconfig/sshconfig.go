// Package sshconfig parses the subset of ssh_config(5) needed to import
// concrete host aliases into a connection manager.
package sshconfig

import (
	"bufio"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// maxIncludeDepth caps nested Include processing.
const maxIncludeDepth = 8

// Entry is one concrete host alias from an ssh_config file.
type Entry struct {
	Alias        string // the Host pattern word, e.g. "prod"
	HostName     string // HostName value, or Alias when absent
	User         string // "" when absent
	Port         int    // 0 when absent
	IdentityFile string // first IdentityFile, with leading ~ expanded to home, "" when absent
}

// Parse reads ssh_config text. home is used to expand "~" in IdentityFile and in Include paths.
// baseDir is the directory relative Include paths resolve against (ssh uses ~/.ssh).
func Parse(r io.Reader, home, baseDir string) ([]Entry, error) {
	p := newParser(home, baseDir)
	if err := p.parse(r, 0); err != nil {
		return nil, err
	}
	return p.resolve(), nil
}

// Load reads the user's config at path (typically ~/.ssh/config). A missing file returns (nil, nil).
func Load(path, home string) ([]Entry, error) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	p := newParser(home, filepath.Dir(path))
	key := canonical(path)
	p.visiting[key] = true
	if err := p.parse(f, 0); err != nil {
		return nil, err
	}
	return p.resolve(), nil
}

// block is one Host section (or the implicit leading section).
type block struct {
	all      bool     // implicit leading block: matches every alias
	patterns []string // Host words, including negations
	settings map[string]string
}

func (b *block) set(key, val string) {
	if _, ok := b.settings[key]; !ok {
		b.settings[key] = val
	}
}

func (b *block) matches(alias string) bool {
	if b.all {
		return true
	}
	matched := false
	for _, pat := range b.patterns {
		if neg, ok := strings.CutPrefix(pat, "!"); ok {
			if wildMatch(neg, alias) {
				return false
			}
			continue
		}
		if wildMatch(pat, alias) {
			matched = true
		}
	}
	return matched
}

type parser struct {
	home, baseDir string
	blocks        []*block
	cur           *block // nil while inside a Match block
	order         []string
	seen          map[string]bool
	visiting      map[string]bool
}

func newParser(home, baseDir string) *parser {
	global := &block{all: true, settings: map[string]string{}}
	return &parser{
		home:     home,
		baseDir:  baseDir,
		blocks:   []*block{global},
		cur:      global,
		seen:     map[string]bool{},
		visiting: map[string]bool{},
	}
}

func (p *parser) parse(r io.Reader, depth int) error {
	br := bufio.NewReader(r)
	first := true
	for {
		line, err := br.ReadString('\n')
		if err != nil && err != io.EOF {
			return err
		}
		if first {
			line = strings.TrimPrefix(line, "\ufeff")
			first = false
		}
		p.line(line, depth)
		if err == io.EOF {
			return nil
		}
	}
}

func (p *parser) line(line string, depth int) {
	line = strings.TrimSpace(line)
	if line == "" || line[0] == '#' {
		return
	}
	i := strings.IndexAny(line, " \t=")
	if i < 0 {
		return // keyword without value
	}
	keyword := strings.ToLower(line[:i])
	rest := strings.TrimLeft(line[i:], " \t")
	if strings.HasPrefix(rest, "=") {
		rest = strings.TrimLeft(rest[1:], " \t")
	}
	args := splitArgs(rest)
	if len(args) == 0 {
		return
	}

	switch keyword {
	case "host":
		b := &block{patterns: args, settings: map[string]string{}}
		p.blocks = append(p.blocks, b)
		p.cur = b
		for _, a := range args {
			if isPattern(a) || p.seen[a] || !b.matches(a) {
				continue
			}
			p.seen[a] = true
			p.order = append(p.order, a)
		}
	case "match":
		p.cur = nil
	case "include":
		if p.cur != nil {
			for _, a := range args {
				p.include(a, depth)
			}
		}
	case "hostname", "user", "identityfile":
		if p.cur != nil {
			p.cur.set(keyword, args[0])
		}
	case "port":
		if p.cur != nil && validPort(args[0]) > 0 {
			p.cur.set(keyword, args[0])
		}
	}
}

func (p *parser) include(pattern string, depth int) {
	if depth+1 > maxIncludeDepth {
		return
	}
	pattern = expandTilde(pattern, p.home)
	if !filepath.IsAbs(pattern) {
		pattern = filepath.Join(p.baseDir, pattern)
	}
	matches, err := filepath.Glob(pattern)
	if err != nil {
		return
	}
	sort.Strings(matches)
	for _, m := range matches {
		key := canonical(m)
		if p.visiting[key] {
			continue
		}
		f, err := os.Open(m)
		if err != nil {
			continue
		}
		if st, err := f.Stat(); err != nil || st.IsDir() {
			f.Close()
			continue
		}
		p.visiting[key] = true
		_ = p.parse(f, depth+1) // unreadable includes are skipped silently
		delete(p.visiting, key)
		f.Close()
	}
}

// resolve applies first-value-wins semantics across blocks in file order.
func (p *parser) resolve() []Entry {
	var out []Entry
	for _, alias := range p.order {
		e := Entry{Alias: alias}
		var hostName, user, port, identity string
		var haveHost, haveUser, havePort, haveIdentity bool
		for _, b := range p.blocks {
			if !b.matches(alias) {
				continue
			}
			if v, ok := b.settings["hostname"]; ok && !haveHost {
				hostName, haveHost = v, true
			}
			if v, ok := b.settings["user"]; ok && !haveUser {
				user, haveUser = v, true
			}
			if v, ok := b.settings["port"]; ok && !havePort {
				port, havePort = v, true
			}
			if v, ok := b.settings["identityfile"]; ok && !haveIdentity {
				identity, haveIdentity = v, true
			}
		}
		e.HostName = alias
		if haveHost {
			e.HostName = hostName
		}
		e.User = user
		if havePort {
			e.Port = validPort(port)
		}
		if haveIdentity {
			e.IdentityFile = expandTilde(identity, p.home)
		}
		out = append(out, e)
	}
	return out
}

func validPort(s string) int {
	n, err := strconv.ParseUint(s, 10, 16)
	if err != nil {
		return 0
	}
	return int(n) // 0 stays 0 (absent)
}

func isPattern(a string) bool {
	return strings.HasPrefix(a, "!") || strings.ContainsAny(a, "*?")
}

func expandTilde(p, home string) string {
	if home == "" {
		return p
	}
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(home, p[2:])
	}
	return p
}

func canonical(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = filepath.Clean(path)
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real
	}
	return abs
}

// splitArgs splits s into whitespace-separated words. Double quotes group
// words; an unquoted '#' at the start of a word begins a comment.
func splitArgs(s string) []string {
	var args []string
	var cur strings.Builder
	inWord, inQuote := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case inQuote:
			if c == '"' {
				inQuote = false
			} else if c == '\\' && i+1 < len(s) && s[i+1] == '"' {
				cur.WriteByte('"')
				i++
			} else {
				cur.WriteByte(c)
			}
		case c == '"':
			inQuote, inWord = true, true
		case c == ' ' || c == '\t':
			if inWord {
				args = append(args, cur.String())
				cur.Reset()
				inWord = false
			}
		case c == '#' && !inWord:
			return args
		default:
			cur.WriteByte(c)
			inWord = true
		}
	}
	if inWord {
		args = append(args, cur.String())
	}
	return args
}

// wildMatch reports whether name matches pattern, where '*' matches any
// sequence of characters and '?' matches exactly one.
func wildMatch(pattern, name string) bool {
	p, n := []rune(pattern), []rune(name)
	pi, ni := 0, 0
	star, mark := -1, 0
	for ni < len(n) {
		switch {
		case pi < len(p) && (p[pi] == '?' || (p[pi] != '*' && p[pi] == n[ni])):
			pi++
			ni++
		case pi < len(p) && p[pi] == '*':
			star, mark = pi, ni
			pi++
		case star >= 0:
			pi = star + 1
			mark++
			ni = mark
		default:
			return false
		}
	}
	for pi < len(p) && p[pi] == '*' {
		pi++
	}
	return pi == len(p)
}
