package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	aurPackage     = "tideftp-bin"
	aurRemoteURL   = "ssh://aur@aur.archlinux.org/" + aurPackage + ".git"
	checksumsAsset = "SHA256SUMS"
	assetX86       = "tideftp-linux-x86_64.tar.gz"
	assetARM       = "tideftp-linux-aarch64.tar.gz"

	waitReleaseStep = "Wait for GitHub release assets"
	publishAURStep  = "Publish " + aurPackage + " to the AUR"
)

var (
	pkgverRE      = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
	sha256RE      = regexp.MustCompile(`^[0-9a-f]{64}$`)
	placeholderRE = regexp.MustCompile(`@[A-Z0-9_]+@`)
	pkgverLineRE  = regexp.MustCompile(`(?m)^pkgver=(\S+)\s*$`)
	pkgrelLineRE  = regexp.MustCompile(`(?m)^pkgrel=([0-9]+)\s*$`)
)

// aurPublisher publishes one released tag to the AUR. Its two steps share state
// through the struct: the wait step records the checksums the publish step
// renders, so the PKGBUILD can only ever carry hashes of published assets.
type aurPublisher struct {
	root       string
	slug       string
	version    string
	authorName string
	authorMail string

	githubURL string
	aurRemote string
	pollEvery time.Duration
	timeout   time.Duration
	client    *http.Client

	shaX86     string
	shaARM     string
	shaLicense string
}

func newAURPublisher(info repoInfo, version string) *aurPublisher {
	return &aurPublisher{
		root:       info.root,
		slug:       githubSlug(info.remoteURL),
		version:    version,
		authorName: info.authorName,
		authorMail: info.authorMail,
		githubURL:  "https://github.com",
		aurRemote:  aurRemoteURL,
		pollEvery:  10 * time.Second,
		timeout:    15 * time.Minute,
		client:     &http.Client{Timeout: 30 * time.Second},
	}
}

func aurSteps(info repoInfo, version string) []releaseStep {
	p := newAURPublisher(info, version)
	return []releaseStep{
		{name: waitReleaseStep, run: p.waitForRelease},
		{name: publishAURStep, run: p.publish},
	}
}

// runAURCommand implements `./release.sh aur [vX.Y.Z]`: publish a tag that is
// already released, either to retry a failed release or to catch the AUR up.
func runAURCommand(args []string) error {
	info, err := inspectRepo()
	if err != nil {
		return err
	}
	version := info.latestTag
	if len(args) > 1 {
		return errors.New("usage: release.sh aur [vX.Y.Z]")
	}
	if len(args) == 1 {
		version = args[0]
	}
	if _, err := parseVersion(version); err != nil {
		return err
	}
	if _, err := runOutput(info.root, "git", "rev-parse", "-q", "--verify", "refs/tags/"+version); err != nil {
		return fmt.Errorf("tag %s does not exist locally; run git fetch --tags", version)
	}
	for _, step := range aurSteps(info, version) {
		fmt.Printf("→ %s\n", step.name)
		out, err := step.run()
		if out != "" {
			fmt.Println(out)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", step.name, err)
		}
	}
	return nil
}

// waitForRelease polls until the release workflow has uploaded SHA256SUMS, then
// records the tarball checksums and the hash of the LICENSE the PKGBUILD
// downloads. Checksums must come from the published assets: a local build is
// not the artifact users download.
func (p *aurPublisher) waitForRelease() (string, error) {
	if p.slug == "" {
		return "", errors.New("origin is not a GitHub remote; cannot locate the release")
	}
	sumsURL := fmt.Sprintf("%s/%s/releases/download/%s/%s", p.githubURL, p.slug, p.version, checksumsAsset)
	deadline := time.Now().Add(p.timeout)
	var sums []byte
	for {
		body, err := p.fetch(sumsURL)
		if err == nil {
			sums = body
			break
		}
		if time.Now().Add(p.pollEvery).After(deadline) {
			return "", fmt.Errorf("%s for %s never appeared (last error: %w)", checksumsAsset, p.version, err)
		}
		time.Sleep(p.pollEvery)
	}

	hashes := parseChecksums(string(sums))
	p.shaX86, p.shaARM = hashes[assetX86], hashes[assetARM]
	if p.shaX86 == "" || p.shaARM == "" {
		return "", fmt.Errorf("%s does not list both %s and %s", checksumsAsset, assetX86, assetARM)
	}

	// Hash the exact URL the PKGBUILD's source array serves, not a local file.
	license, err := p.fetch(fmt.Sprintf("%s/%s/raw/%s/LICENSE", p.githubURL, p.slug, p.version))
	if err != nil {
		return "", fmt.Errorf("fetch LICENSE at %s (the PKGBUILD installs it from the tag): %w", p.version, err)
	}
	if len(license) == 0 {
		return "", fmt.Errorf("LICENSE at %s is empty", p.version)
	}
	sum := sha256.Sum256(license)
	p.shaLicense = hex.EncodeToString(sum[:])

	return fmt.Sprintf("x86_64  %s\naarch64 %s\nLICENSE %s", p.shaX86, p.shaARM, p.shaLicense), nil
}

func (p *aurPublisher) fetch(url string) ([]byte, error) {
	resp, err := p.client.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: HTTP %d", url, resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
}

func (p *aurPublisher) publish() (string, error) {
	if p.shaX86 == "" || p.shaARM == "" || p.shaLicense == "" {
		return "", errors.New("release checksums have not been read yet")
	}
	pkgver := strings.TrimPrefix(p.version, "v")
	template, err := os.ReadFile(filepath.Join(p.root, "packaging", "aur", "PKGBUILD.in"))
	if err != nil {
		return "", fmt.Errorf("read PKGBUILD template: %w", err)
	}
	work, err := os.MkdirTemp("", "tideftp-aur-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(work)

	repo := filepath.Join(work, "pkg")
	if out, err := runOutput(work, "git", "clone", "--quiet", p.aurRemote, repo); err != nil {
		return out, fmt.Errorf("clone %s (is your SSH key registered on the AUR?): %w", p.aurRemote, err)
	}

	// The AUR hands out an empty repository for any unclaimed name, so only a
	// committed PKGBUILD means the package exists.
	oldVer, oldRel := "", 0
	if old, err := os.ReadFile(filepath.Join(repo, "PKGBUILD")); err == nil {
		oldVer, oldRel = pkgbuildVersion(string(old))
	}

	// Start at the published pkgrel for this pkgver so a re-run with nothing
	// new reports "nothing to publish" instead of bumping pkgrel every time.
	pkgrel := 1
	if oldVer == pkgver && oldRel > 0 {
		pkgrel = oldRel
	}
	if err := p.render(repo, string(template), pkgver, pkgrel); err != nil {
		return "", err
	}
	if _, err := runOutput(repo, "git", "add", "-N", "PKGBUILD", ".SRCINFO"); err != nil {
		return "", errors.New("stage PKGBUILD and .SRCINFO")
	}
	if diff, _ := runOutput(repo, "git", "diff", "--stat", "--", "PKGBUILD", ".SRCINFO"); diff == "" {
		return fmt.Sprintf("%s %s-%d is already on the AUR; nothing to publish", aurPackage, pkgver, pkgrel), nil
	}
	if oldVer == pkgver {
		// Same version, different content: that is a new build of it.
		pkgrel = oldRel + 1
		if err := p.render(repo, string(template), pkgver, pkgrel); err != nil {
			return "", err
		}
	}

	message := fmt.Sprintf("Update to %s-%d", pkgver, pkgrel)
	if oldVer == "" {
		message = fmt.Sprintf("Add %s %s-%d", aurPackage, pkgver, pkgrel)
	}
	if out, err := runOutput(repo, "git", "add", "PKGBUILD", ".SRCINFO"); err != nil {
		return out, errors.New("stage PKGBUILD and .SRCINFO")
	}
	commit := []string{}
	if p.authorName != "" && p.authorMail != "" {
		commit = append(commit, "-c", "user.name="+p.authorName, "-c", "user.email="+p.authorMail)
	}
	commit = append(commit, "commit", "--quiet", "-m", message)
	if out, err := runOutput(repo, "git", commit...); err != nil {
		return out, errors.New("commit to the AUR checkout")
	}
	stat, _ := runOutput(repo, "git", "show", "--stat", "--format=%s", "HEAD")
	if out, err := runOutput(repo, "git", "push", "origin", "HEAD:refs/heads/master"); err != nil {
		return stat + "\n" + out, fmt.Errorf("push to the AUR: %w", err)
	}
	return stat, nil
}

// render writes PKGBUILD and the .SRCINFO generated from it, so the two can
// never disagree.
func (p *aurPublisher) render(repo, template, pkgver string, pkgrel int) error {
	pkgbuild, err := renderPKGBUILD(template, pkgver, pkgrel, p.shaX86, p.shaARM, p.shaLicense)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(repo, "PKGBUILD"), []byte(pkgbuild), 0o644); err != nil {
		return err
	}
	srcinfo, err := printSRCINFO(repo)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(repo, ".SRCINFO"), srcinfo, 0o644)
}

func printSRCINFO(dir string) ([]byte, error) {
	cmd := exec.Command("makepkg", "--printsrcinfo")
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("makepkg --printsrcinfo (install base-devel): %w\n%s", err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

// renderPKGBUILD fills the template. A placeholder left behind would publish a
// PKGBUILD that cannot build, so any survivor is an error.
func renderPKGBUILD(template, pkgver string, pkgrel int, shaX86, shaARM, shaLicense string) (string, error) {
	if !pkgverRE.MatchString(pkgver) {
		return "", fmt.Errorf("%q is not a release version the AUR can package", pkgver)
	}
	if pkgrel < 1 {
		return "", fmt.Errorf("pkgrel %d must be positive", pkgrel)
	}
	for name, sum := range map[string]string{"x86_64": shaX86, "aarch64": shaARM, "LICENSE": shaLicense} {
		if !sha256RE.MatchString(sum) {
			return "", fmt.Errorf("%s checksum %q is not a sha256 digest", name, sum)
		}
	}
	out := strings.NewReplacer(
		"@PKGVER@", pkgver,
		"@PKGREL@", strconv.Itoa(pkgrel),
		"@SHA256_X86_64@", shaX86,
		"@SHA256_AARCH64@", shaARM,
		"@SHA256_LICENSE@", shaLicense,
	).Replace(template)
	if left := placeholderRE.FindAllString(out, -1); len(left) > 0 {
		return "", fmt.Errorf("unresolved placeholders in PKGBUILD template: %s", strings.Join(left, ", "))
	}
	return out, nil
}

// parseChecksums reads `sha256sum` output into a name → digest map.
func parseChecksums(sums string) map[string]string {
	out := map[string]string{}
	for _, line := range nonEmptyLines(sums) {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		out[strings.TrimPrefix(fields[1], "*")] = fields[0]
	}
	return out
}

// pkgbuildVersion returns the pkgver and pkgrel a PKGBUILD declares, or zero
// values when it declares none.
func pkgbuildVersion(pkgbuild string) (string, int) {
	ver := ""
	if m := pkgverLineRE.FindStringSubmatch(pkgbuild); m != nil {
		ver = m[1]
	}
	rel := 0
	if m := pkgrelLineRE.FindStringSubmatch(pkgbuild); m != nil {
		rel, _ = strconv.Atoi(m[1])
	}
	return ver, rel
}
