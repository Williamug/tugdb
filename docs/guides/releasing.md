# Releasing TugDB

How a version gets from `develop` to a GitHub release people can install. Building the packages publishes nothing; tagging and publishing are separate, deliberate steps.

## What a release contains

`make release VERSION=v1.0.0` writes `dist/v1.0.0/`:

| File | Contents |
|---|---|
| `tugdb_v1.0.0_darwin_arm64.tar.gz`, `…_darwin_amd64…` | `tug` for macOS, and both Linux runners (`tug-linux-amd64`, `tug-linux-arm64`) that `migrate` copies to servers |
| `tugdb_v1.0.0_linux_amd64.tar.gz`, `…_linux_arm64…` | `tug` for Linux (also the runner for servers of its own architecture), and the runner for the other architecture |
| `SHA256SUMS` | Checksums of the packages; the install script refuses a package that doesn't match |
| `tugdb.rb` | Homebrew formula with the release's URLs and checksums, for a tap |

Every package also has `README.md`, `CHANGELOG.md`, `LICENSE` (Apache 2.0) and `NOTICE`.

All binaries of a release are built with the same version and commit (`tug version` → `TugDB v1.0.0 (commit 1a2b3c4)`), statically (`CGO_ENABLED=0`) and with `-trimpath`. `tug` refuses a runner that prints a different line, so packages must never mix builds.

Windows isn't packaged: the CLI builds, but has never been tested there (SSH agent, credential store). Windows users run the Linux package under WSL.

## Steps

1. **Everything for the release is merged into `develop`, with CI green.** The lab passes: `go test -race ./...`, `make lab-e2e DST=vps-mariadb` and `DST=vps-mysql`, the try-it steps.
2. **Release notes:** `docs/releases/<version>.md`, with absolute links pinned to the tag (relative links don't work on the release page), and the CHANGELOG's "Unreleased" headings for the release's changes become `<version>`. Update the version in the README's status, the [real-migration guide](first-real-migration.md) (status and step 1) and [troubleshooting](../troubleshooting.md) (the install row).
3. **Merge `develop` into `main`** (pull request).
4. **Tag `main`:** `git tag -a v1.0.0 -m "TugDB v1.0.0" && git push origin v1.0.0`.
5. **Build from the tag** with a clean working tree: `make release VERSION=v1.0.0`. The script refuses uncommitted changes.
6. **Check the packages:** install one with the install script pointed at the folder, then run a lab migration with the installed `tug`:

   ```bash
   TUGDB_VERSION=v1.0.0 TUGDB_DOWNLOAD_URL="file://$PWD/dist/v1.0.0" \
     TUGDB_INSTALL_DIR=/tmp/tug-check/share TUGDB_BIN_DIR=/tmp/tug-check/bin sh scripts/install.sh
   ```

7. **Publish the GitHub release** with the packages and `SHA256SUMS`:

   ```bash
   gh release create v1.0.0 dist/v1.0.0/*.tar.gz dist/v1.0.0/SHA256SUMS \
     --title "TugDB v1.0.0" --notes-file docs/releases/v1.0.0.md
   # a release candidate (v1.0.0-rc.1): add --prerelease
   ```

   The install script fetches `releases/latest`, so it serves the new version at once. GitHub leaves pre-releases out of "latest": a release candidate is installed with `TUGDB_VERSION=v1.0.0-rc.1`.
8. **Homebrew** (once a tap repository exists, e.g. `Williamug/homebrew-tap`): copy `dist/v1.0.0/tugdb.rb` to `Formula/tugdb.rb` there. Users then `brew install williamug/tap/tugdb`.

The install script and the downloads only work for everyone once the repository (or at least its releases) is public.

## Tested before v1.0.0

With a test version built by the script (`ALLOW_DIRTY=1 scripts/release.sh v0.0.0-test`):

- The packages hold the files above; archives carry no macOS metadata and are owned by root.
- The install script on macOS (Apple silicon) and Linux (the lab VPS, ARM64): installs, links `tug`, prints its version. With one byte changed in a package: refused, nothing installed.
- The installed `tug`, called through its symlink, found its runner, deployed it to the ARM64 lab VPS (which printed the same version line) and completed a lab migration.
- With the runner swapped for one from another build: refused before the migration started.
- The Homebrew formula is valid Ruby; installing through Homebrew needs a tap and is tested when one exists.
