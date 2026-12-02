package sshconfig

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func parse(t *testing.T, text, home, base string) []Entry {
	t.Helper()
	got, err := Parse(strings.NewReader(text), home, base)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return got
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestMultiAliasHostLine(t *testing.T) {
	got := parse(t, `
# comment
Host a b c
    User deploy
    Port 2200
Host b
    User other
`, "/home/u", "/home/u/.ssh")
	want := []Entry{
		{Alias: "a", HostName: "a", User: "deploy", Port: 2200},
		{Alias: "b", HostName: "b", User: "deploy", Port: 2200}, // first value wins
		{Alias: "c", HostName: "c", User: "deploy", Port: 2200},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

func TestHostStarDefaultsAfterAndBefore(t *testing.T) {
	after := parse(t, `
Host prod
    HostName prod.example.com
    User alice
Host *
    User bob
    Port 2222
    IdentityFile ~/.ssh/id_default
`, "/h", "/h/.ssh")
	wantAfter := []Entry{{Alias: "prod", HostName: "prod.example.com", User: "alice", Port: 2222, IdentityFile: "/h/.ssh/id_default"}}
	if !reflect.DeepEqual(after, wantAfter) {
		t.Fatalf("after: got %+v want %+v", after, wantAfter)
	}

	before := parse(t, `
Host *
    User bob
Host prod
    HostName prod.example.com
    User alice
    Port 22
`, "/h", "/h/.ssh")
	wantBefore := []Entry{{Alias: "prod", HostName: "prod.example.com", User: "bob", Port: 22}}
	if !reflect.DeepEqual(before, wantBefore) {
		t.Fatalf("before: got %+v want %+v", before, wantBefore)
	}
}

func TestSettingsBeforeFirstHostApplyToAll(t *testing.T) {
	got := parse(t, "User root\nHost x\n  User nobody\nHost y\n", "", "")
	want := []Entry{
		{Alias: "x", HostName: "x", User: "root"},
		{Alias: "y", HostName: "y", User: "root"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v want %+v", got, want)
	}
}

func TestNegationAndPatterns(t *testing.T) {
	got := parse(t, `
Host web-* !web-secret
    User webuser
Host web-1 web-secret db?
    Port 2022
Host *.corp !bad.corp
    User corp
Host good.corp bad.corp
    HostName x
`, "", "")
	want := []Entry{
		{Alias: "web-1", HostName: "web-1", User: "webuser", Port: 2022},
		{Alias: "web-secret", HostName: "web-secret", Port: 2022},
		{Alias: "good.corp", HostName: "x", User: "corp"},
		{Alias: "bad.corp", HostName: "x"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

func TestSelfNegatedAliasNotEmitted(t *testing.T) {
	got := parse(t, "Host a !a b\n", "", "")
	want := []Entry{{Alias: "b", HostName: "b"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v want %+v", got, want)
	}
}

func TestMatchIgnored(t *testing.T) {
	got := parse(t, `
Host a
    User one
Match host a
    User two
    Port 99
Host b
    Port 5
Match all
    HostName hidden
    User three
`, "", "")
	want := []Entry{
		{Alias: "a", HostName: "a", User: "one"},
		{Alias: "b", HostName: "b", Port: 5},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

func TestEqualsAndQuotesAndCase(t *testing.T) {
	got := parse(t, `
HOST=svc "my svc"
  hostname = svc.example.com
  USER="john doe"
  Port=2201 # trailing comment
  IdentityFile "/keys/my key"
  IdentityFile /keys/second
`, "", "")
	want := []Entry{
		{Alias: "svc", HostName: "svc.example.com", User: "john doe", Port: 2201, IdentityFile: "/keys/my key"},
		{Alias: "my svc", HostName: "svc.example.com", User: "john doe", Port: 2201, IdentityFile: "/keys/my key"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

func TestTildeExpansion(t *testing.T) {
	got := parse(t, "Host a\n IdentityFile ~/.ssh/id_a\nHost b\n IdentityFile ~\nHost c\n IdentityFile ~other/x\n", "/home/u", "")
	ids := []string{got[0].IdentityFile, got[1].IdentityFile, got[2].IdentityFile}
	want := []string{"/home/u/.ssh/id_a", "/home/u", "~other/x"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("got %v want %v", ids, want)
	}
}

func TestBadPort(t *testing.T) {
	for _, p := range []string{"abc", "0", "65536", "-1", "+22", "22x", "", "99999999999999999999"} {
		got := parse(t, "Host a\n Port "+p+"\n", "", "")
		if len(got) != 1 || got[0].Port != 0 {
			t.Errorf("Port %q: got %+v, want Port 0", p, got)
		}
	}
	got := parse(t, "Host a\n Port 65535\n", "", "")
	if got[0].Port != 65535 {
		t.Errorf("Port 65535: got %d", got[0].Port)
	}
}

func TestDuplicateAliasesAndOrder(t *testing.T) {
	got := parse(t, "Host b\n User x\nHost a b\n User y\nHost b\n", "", "")
	want := []Entry{
		{Alias: "b", HostName: "b", User: "x"},
		{Alias: "a", HostName: "a", User: "y"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v want %+v", got, want)
	}
}

func TestIncludeGlobAndCycle(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, ".ssh")
	write(t, filepath.Join(base, "config"), `
Host first
    User u1
Include conf.d/*.conf
Include ~/extra
Include missing-file
Host last
`)
	write(t, filepath.Join(base, "conf.d", "20-b.conf"), "Host b\n  HostName b.example.com\n")
	write(t, filepath.Join(base, "conf.d", "10-a.conf"), "Host a\n  Port 2200\nInclude ../config\n") // cycle back to config
	write(t, filepath.Join(dir, "extra"), "Host extra\n  User ex\n")

	got, err := Load(filepath.Join(base, "config"), dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []Entry{
		{Alias: "first", HostName: "first", User: "u1"},
		{Alias: "a", HostName: "a", Port: 2200},
		{Alias: "b", HostName: "b.example.com"},
		{Alias: "extra", HostName: "extra", User: "ex"},
		{Alias: "last", HostName: "last"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

func TestIncludeSelfCycleViaParse(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "a"), "Host a\nInclude a\n")
	got := parse(t, "Include a\n", "", dir)
	want := []Entry{{Alias: "a", HostName: "a"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v want %+v", got, want)
	}
}

func TestIncludeDepthCap(t *testing.T) {
	dir := t.TempDir()
	// chain f0 -> f1 -> ... -> f11; each defines host hN.
	for i := range 12 {
		content := "Host h" + string(rune('a'+i)) + "\n"
		if i < 11 {
			content += "Include f" + string(rune('a'+i+1)) + "\n"
		}
		write(t, filepath.Join(dir, "f"+string(rune('a'+i))), content)
	}
	got := parse(t, "Include fa\n", "", dir)
	// fa is depth 1 ... the 8th nested file (fh) is depth 8; fi would be 9.
	if len(got) != 8 {
		t.Fatalf("got %d entries (%+v), want 8", len(got), got)
	}
}

func TestIncludeInheritsHostContext(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "inc"), "User fromInclude\n")
	got := parse(t, "Host a\nInclude inc\n", "", dir)
	want := []Entry{{Alias: "a", HostName: "a", User: "fromInclude"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v want %+v", got, want)
	}
}

func TestLoadMissingFile(t *testing.T) {
	got, err := Load(filepath.Join(t.TempDir(), "nope"), "/h")
	if got != nil || err != nil {
		t.Fatalf("got %v, %v; want nil, nil", got, err)
	}
}

func TestMalformedInputDoesNotPanic(t *testing.T) {
	inputs := []string{
		"", "\n\n", "Host", "Host ", "Host =", "=", "= x", `Host "unterminated`,
		"Include", "Include \"", "Include [", "Match", "Port", "\x00\xff\xfe",
		"\ufeffHost bom\n", "Host a\r\n User u\r\n", "Host !\n", "Host ***???\n",
	}
	for _, in := range inputs {
		if _, err := Parse(strings.NewReader(in), "", ""); err != nil {
			t.Errorf("Parse(%q): %v", in, err)
		}
	}
	got := parse(t, "\ufeffHost bom\r\n User u\r\n", "", "")
	want := []Entry{{Alias: "bom", HostName: "bom", User: "u"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v want %+v", got, want)
	}
}

func TestWildMatch(t *testing.T) {
	cases := []struct {
		pat, s string
		want   bool
	}{
		{"*", "", true}, {"*", "abc", true}, {"a*c", "abbbc", true}, {"a*c", "abbbd", false},
		{"a?c", "abc", true}, {"a?c", "ac", false}, {"*.x*", "a.xy", true}, {"a", "A", false},
		{"**a", "ba", true}, {"?", "", false},
	}
	for _, c := range cases {
		if got := wildMatch(c.pat, c.s); got != c.want {
			t.Errorf("wildMatch(%q,%q)=%v want %v", c.pat, c.s, got, c.want)
		}
	}
}
