#!/bin/sh
# Install TugDB on macOS or Linux:
#
#   curl -fsSL https://raw.githubusercontent.com/Williamug/tugdb/main/scripts/install.sh | sh
#
# Settings (environment variables):
#   TUGDB_VERSION       version to install, e.g. v1.0.0 (default: the latest release)
#   TUGDB_INSTALL_DIR   where packages go (default: ~/.local/share/tugdb); each
#                       version in its own folder, so an older one stays usable
#   TUGDB_BIN_DIR       where the tug command is linked (default: ~/.local/bin)
#   TUGDB_DOWNLOAD_URL  folder holding the packages and SHA256SUMS, instead of
#                       the GitHub release (a mirror, or file:// for testing);
#                       needs TUGDB_VERSION
#
# The package is checked against the release's SHA256SUMS before anything is
# installed. Nothing outside the two folders above is touched; no sudo.
set -eu

say() { printf '%s\n' "$*"; }
fail() { printf 'tugdb install: %s\n' "$*" >&2; exit 1; }

version="${TUGDB_VERSION:-latest}"
install_dir="${TUGDB_INSTALL_DIR:-$HOME/.local/share/tugdb}"
bin_dir="${TUGDB_BIN_DIR:-$HOME/.local/bin}"
releases="https://github.com/Williamug/tugdb/releases"

case "$(uname -s)" in
  Darwin) os=darwin ;;
  Linux) os=linux ;;
  *) fail "TugDB runs on macOS and Linux (on Windows, use WSL); this is $(uname -s)" ;;
esac
case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  arm64 | aarch64) arch=arm64 ;;
  *) fail "unsupported processor $(uname -m)" ;;
esac
command -v curl >/dev/null 2>&1 || fail "curl is needed"
if command -v sha256sum >/dev/null 2>&1; then
  sha256() { sha256sum "$1" | cut -d' ' -f1; }
elif command -v shasum >/dev/null 2>&1; then
  sha256() { shasum -a 256 "$1" | cut -d' ' -f1; }
else
  fail "sha256sum or shasum is needed to check the download"
fi

if [ -n "${TUGDB_DOWNLOAD_URL:-}" ]; then
  [ "$version" != latest ] || fail "TUGDB_DOWNLOAD_URL needs TUGDB_VERSION"
  url="${TUGDB_DOWNLOAD_URL%/}"
else
  if [ "$version" = latest ]; then
    # GitHub redirects /releases/latest to /releases/tag/<version>.
    # With no final release (only pre-releases, which "latest" skips), it
    # redirects to /releases instead.
    latest="$(curl -fsSLI -o /dev/null -w '%{url_effective}' "$releases/latest")" || fail "cannot reach $releases (network?)"
    case "$latest" in
      */releases/tag/*) version="${latest##*/}" ;;
      *) fail "there is no final TugDB release yet, only release candidates. Pick one from $releases and install it with TUGDB_VERSION, e.g.: curl -fsSL https://raw.githubusercontent.com/Williamug/tugdb/main/scripts/install.sh | TUGDB_VERSION=v1.0.0-rc.1 sh" ;;
    esac
  fi
  url="$releases/download/$version"
fi
case "$version" in v[0-9]*) ;; *) fail "not a version: $version" ;; esac

name="tugdb_${version}_${os}_${arch}"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT INT TERM

say "Downloading TugDB $version for $os/$arch"
curl -fsSL -o "$tmp/$name.tar.gz" "$url/$name.tar.gz" || fail "download failed: $url/$name.tar.gz"
curl -fsSL -o "$tmp/SHA256SUMS" "$url/SHA256SUMS" || fail "download failed: $url/SHA256SUMS"
want="$(awk -v f="$name.tar.gz" '$2 == f {print $1}' "$tmp/SHA256SUMS")"
[ -n "$want" ] || fail "$name.tar.gz is not listed in SHA256SUMS"
got="$(sha256 "$tmp/$name.tar.gz")"
[ "$got" = "$want" ] || fail "checksum mismatch for $name.tar.gz (expected $want, got $got): not installed"
say "Checksum verified"

tar -xzf "$tmp/$name.tar.gz" -C "$tmp"
dest="$install_dir/$version"
mkdir -p "$install_dir" "$bin_dir"
rm -rf "$dest.new"
mv "$tmp/$name" "$dest.new"
rm -rf "$dest"
mv "$dest.new" "$dest"
# tug follows this link to find the Linux runners installed next to it.
ln -sf "$dest/tug" "$bin_dir/tug"

say "Installed $("$bin_dir/tug" version) in $dest"
say "The command: $bin_dir/tug"
case ":$PATH:" in
  *":$bin_dir:"*) ;;
  *) say "" && say "$bin_dir is not in your PATH. Add it, e.g.: echo 'export PATH=\"$bin_dir:\$PATH\"' >> ~/.profile" ;;
esac
