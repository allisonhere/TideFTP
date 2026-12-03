package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testSlug   = "example/TideFTP"
	testSumX86 = "d829555fe7575cc9cad2cc9791fbce5166aaba70e2fd97c29b70a3c1acc3d3d5"
	testSumARM = "333b80b705262895eb424bd4a78dacb3c8a74186cc0285e2af167b42acc03e7c"
)

func TestRenderPKGBUILDFillsEveryPlaceholder(t *testing.T) {
	template, err := os.ReadFile(filepath.Join("..", "..", "packaging", "aur", "PKGBUILD.in"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := renderPKGBUILD(string(template), "1.2.3", 2, testSumX86, testSumARM, testSumX86)
	if err != nil {
		t.Fatal(err)
	}
	ver, rel := pkgbuildVersion(out)
	if ver != "1.2.3" || rel != 2 {
		t.Fatalf("rendered version = %s-%d", ver, rel)
	}
	if !strings.Contains(out, "sha256sums_aarch64=('"+testSumARM+"')") {
		t.Fatal("aarch64 checksum missing from PKGBUILD")
	}
}

func TestRenderPKGBUILDRejectsBadInput(t *testing.T) {
	for name, call := range map[string]func() (string, error){
		"leftover placeholder": func() (string, error) {
			return renderPKGBUILD("pkgver=@PKGVER@\n@SHA256_ICON@", "1.2.3", 1, testSumX86, testSumARM, testSumX86)
		},
		"v prefix": func() (string, error) {
			return renderPKGBUILD("@PKGVER@", "v1.2.3", 1, testSumX86, testSumARM, testSumX86)
		},
		"short hash": func() (string, error) { return renderPKGBUILD("@PKGVER@", "1.2.3", 1, "abc", testSumARM, testSumX86) },
		"zero pkgrel": func() (string, error) {
			return renderPKGBUILD("@PKGVER@", "1.2.3", 0, testSumX86, testSumARM, testSumX86)
		},
		"empty license": func() (string, error) { return renderPKGBUILD("@PKGVER@", "1.2.3", 1, testSumX86, testSumARM, "") },
	} {
		if _, err := call(); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestParseChecksums(t *testing.T) {
	got := parseChecksums(testSumX86 + "  " + assetX86 + "\n" + testSumARM + " *" + assetARM + "\n\nnot a checksum line\n")
	if got[assetX86] != testSumX86 || got[assetARM] != testSumARM || len(got) != 2 {
		t.Fatalf("parseChecksums = %v", got)
	}
}

// fakeGitHub serves the two URLs the publisher reads for one tag.
func fakeGitHub(t *testing.T, version, license string, missingSums *atomic.Int32) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/"+testSlug+"/releases/download/"+version+"/SHA256SUMS", func(w http.ResponseWriter, r *http.Request) {
		if missingSums != nil && missingSums.Add(-1) >= 0 {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(testSumX86 + "  " + assetX86 + "\n" + testSumARM + "  " + assetARM + "\n"))
	})
	mux.HandleFunc("/"+testSlug+"/raw/"+version+"/LICENSE", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(license))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func newTestPublisher(t *testing.T, server *httptest.Server, aurRemote, version string) *aurPublisher {
	t.Helper()
	p := newAURPublisher(repoInfo{
		root:       filepath.Join("..", ".."),
		remoteURL:  "git@github.com:" + testSlug + ".git",
		authorName: "Release Test",
		authorMail: "release@example.com",
	}, version)
	p.githubURL = server.URL
	p.aurRemote = aurRemote
	p.pollEvery = time.Millisecond
	p.timeout = 5 * time.Second
	return p
}

func publishOnce(t *testing.T, p *aurPublisher) string {
	t.Helper()
	if out, err := p.waitForRelease(); err != nil {
		t.Fatalf("waitForRelease: %v\n%s", err, out)
	}
	out, err := p.publish()
	if err != nil {
		t.Fatalf("publish: %v\n%s", err, out)
	}
	return out
}

func TestPublishPicksPkgrelAgainstAUR(t *testing.T) {
	for _, tool := range []string{"git", "makepkg"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " is not installed")
		}
	}
	remote := filepath.Join(t.TempDir(), "aur.git")
	mustRun(t, "", "git", "init", "--bare", remote)
	published := func() (string, int) {
		return pkgbuildVersion(mustRun(t, "", "git", "--git-dir", remote, "show", "master:PKGBUILD"))
	}

	// A brand-new package starts at pkgrel 1 and carries a matching .SRCINFO.
	v1 := fakeGitHub(t, "v1.2.3", "MIT one\n", nil)
	publishOnce(t, newTestPublisher(t, v1, remote, "v1.2.3"))
	if ver, rel := published(); ver != "1.2.3" || rel != 1 {
		t.Fatalf("after first publish: %s-%d", ver, rel)
	}
	if srcinfo := mustRun(t, "", "git", "--git-dir", remote, "show", "master:.SRCINFO"); !strings.Contains(srcinfo, "pkgver = 1.2.3") {
		t.Fatalf(".SRCINFO out of step with PKGBUILD:\n%s", srcinfo)
	}

	// Re-running with nothing new must not push or bump pkgrel.
	head := mustRun(t, "", "git", "--git-dir", remote, "rev-parse", "master")
	if out := publishOnce(t, newTestPublisher(t, v1, remote, "v1.2.3")); !strings.Contains(out, "nothing to publish") {
		t.Fatalf("second publish output = %q", out)
	}
	if got := mustRun(t, "", "git", "--git-dir", remote, "rev-parse", "master"); got != head {
		t.Fatal("an unchanged publish moved the AUR branch")
	}

	// Same pkgver with different content is a new build of it.
	changed := fakeGitHub(t, "v1.2.3", "MIT two\n", nil)
	publishOnce(t, newTestPublisher(t, changed, remote, "v1.2.3"))
	if ver, rel := published(); ver != "1.2.3" || rel != 2 {
		t.Fatalf("after changed publish: %s-%d", ver, rel)
	}

	// A new pkgver resets pkgrel to 1.
	v2 := fakeGitHub(t, "v1.3.0", "MIT one\n", nil)
	publishOnce(t, newTestPublisher(t, v2, remote, "v1.3.0"))
	if ver, rel := published(); ver != "1.3.0" || rel != 1 {
		t.Fatalf("after new version: %s-%d", ver, rel)
	}
}

func TestWaitForReleasePollsUntilChecksumsAppear(t *testing.T) {
	var missing atomic.Int32
	missing.Store(3)
	server := fakeGitHub(t, "v1.2.3", "MIT\n", &missing)
	p := newTestPublisher(t, server, "unused", "v1.2.3")
	if out, err := p.waitForRelease(); err != nil {
		t.Fatalf("waitForRelease: %v\n%s", err, out)
	}
	if p.shaX86 != testSumX86 || p.shaARM != testSumARM || p.shaLicense == "" {
		t.Fatalf("checksums not recorded: %+v", p)
	}
}

func TestWaitForReleaseGivesUpWhenChecksumsNeverAppear(t *testing.T) {
	var missing atomic.Int32
	missing.Store(1 << 20)
	server := fakeGitHub(t, "v1.2.3", "MIT\n", &missing)
	p := newTestPublisher(t, server, "unused", "v1.2.3")
	p.timeout = 50 * time.Millisecond
	if _, err := p.waitForRelease(); err == nil {
		t.Fatal("expected a timeout error")
	}
	if _, err := p.publish(); err == nil {
		t.Fatal("publish must refuse to run without release checksums")
	}
}
