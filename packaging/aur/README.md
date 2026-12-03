# AUR packaging

TideFTP ships to the AUR as **`tideftp-bin`**, which repackages the release
tarballs published by `.github/workflows/release.yml`.

## Why a `-bin` package

The release workflow already publishes static, CGO-free binaries for
linux/amd64 and linux/arm64, so the AUR package is the exact artifact that was
built and released, and it installs without a Go toolchain.

The PKGBUILD installs the MIT licence from the tag, so **every tag it packages
must contain a LICENSE file**.

## Files

| File | Purpose |
| --- | --- |
| `PKGBUILD.in` | The template. Edit this, never a rendered `PKGBUILD`. |
| `../../cmd/release/aur.go` | Substitutes version, `pkgrel`, and checksums into the template and pushes to the AUR. |

Placeholders: `@PKGVER@`, `@PKGREL@`, `@SHA256_X86_64@`, `@SHA256_AARCH64@`,
`@SHA256_LICENSE@`. Rendering fails if any placeholder survives, so a typo can
never publish a PKGBUILD that cannot build.

## Publishing

`./release.sh` publishes to the AUR as the last step of a release. To publish a
tag that is already released (a retry, or catching up an out-of-date flag):

```
./release.sh aur            # latest tag
./release.sh aur v0.4.6     # a specific tag
```

Either way it:

1. Waits for the GitHub release to carry `SHA256SUMS`.
2. Reads the tarball checksums from that published `SHA256SUMS`, and hashes the
   `LICENSE` the PKGBUILD downloads from the tag.
3. Clones the AUR repo and picks `pkgrel`: `1` for a new `pkgver`, the
   published value when nothing changed (the step then does nothing), and one
   more when the same `pkgver` is re-rendered with different content.
4. Renders the PKGBUILD, generates `.SRCINFO` with `makepkg --printsrcinfo`,
   commits, and pushes to the AUR's `master` branch.

The AUR serves an empty git repository for any package name, so a successful
clone does not mean the package exists — only a committed `PKGBUILD` does.

## First-time setup

Register an AUR account and add your SSH public key under **My Account → SSH
Public Key**, then:

```
Host aur.archlinux.org
  User aur
  IdentityFile ~/.ssh/id_ed25519
```
