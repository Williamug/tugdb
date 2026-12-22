#!/usr/bin/env bash
# release.sh builds the TugDB release packages into dist/<version>/:
#
#   tugdb_<version>_<os>_<arch>.tar.gz   tug, plus the Linux runner(s) it
#                                        copies to servers, README, CHANGELOG,
#                                        LICENSE, NOTICE
#   SHA256SUMS                           checksums of the packages
#   tugdb.rb                             Homebrew formula for a tap
#
# Usage: scripts/release.sh v1.0.0
#
# It publishes nothing. docs/development/releasing.md describes the steps after.
set -euo pipefail

version="${1:?usage: scripts/release.sh vX.Y.Z}"
[[ "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]] || { echo "version must look like v1.2.3, not $version" >&2; exit 1; }
cd "$(dirname "$0")/.."
if [ -n "$(git status --porcelain)" ] && [ -z "${ALLOW_DIRTY:-}" ]; then
  echo "the working tree has uncommitted changes: a release must be built from a commit (ALLOW_DIRTY=1 to try anyway)" >&2
  exit 1
fi

pkg=github.com/williamug/tugdb
commit="$(git rev-parse --short=7 HEAD)"
# Every binary of a release carries the same version and commit: the runner
# a tug copies to a server must print exactly what tug prints, or tug refuses
# to use it.
ldflags="-s -w -buildid= -X $pkg/internal/app.Version=$version -X $pkg/internal/app.Commit=$commit"
out="dist/$version"
rm -rf "$out"
mkdir -p "$out/build"

build() { # os arch file
  CGO_ENABLED=0 GOOS="$1" GOARCH="$2" go build -trimpath -ldflags "$ldflags" -o "$3" ./cmd/tug
}

# Plain archives: no macOS metadata (GNU tar warns about it on servers), and
# owned by root rather than whoever built them.
if [[ "$(tar --version 2>/dev/null)" == *bsdtar* ]]; then
  export COPYFILE_DISABLE=1
  tarflags=(--no-xattrs --no-mac-metadata --uid 0 --gid 0 --uname root --gname root)
else
  tarflags=(--owner=0 --group=0 --no-xattrs)
fi

echo "Building $version (commit $commit)"
for arch in amd64 arm64; do
  build linux "$arch" "$out/build/tug-linux-$arch"
done

# Computers TugDB runs on. Windows: use the Linux package under WSL (the
# Windows build is untested).
for target in darwin/arm64 darwin/amd64 linux/amd64 linux/arm64; do
  os="${target%/*}" arch="${target#*/}"
  name="tugdb_${version}_${os}_${arch}"
  dir="$out/build/$name"
  mkdir -p "$dir"
  if [ "$os" = linux ]; then
    cp "$out/build/tug-linux-$arch" "$dir/tug"
  else
    build "$os" "$arch" "$dir/tug"
  fi
  # The runners tug copies to Linux servers, next to it. On Linux, tug is
  # itself the runner for servers of its own architecture.
  for r in amd64 arm64; do
    if [ "$os/$arch" != "linux/$r" ]; then
      cp "$out/build/tug-linux-$r" "$dir/tug-linux-$r"
    fi
  done
  cp README.md CHANGELOG.md "$dir/"
  cp LICENSE NOTICE "$dir/"
  tar -C "$out/build" "${tarflags[@]}" -czf "$out/$name.tar.gz" "$name"
  echo "  $name.tar.gz"
done
rm -rf "$out/build"

if command -v sha256sum >/dev/null 2>&1; then sum=(sha256sum); else sum=(shasum -a 256); fi
(cd "$out" && "${sum[@]}" ./*.tar.gz | sed 's| \./| |' > SHA256SUMS)

# Homebrew formula: tug and its runners go to libexec together, tug is
# linked into bin (tug follows the link to find the runners).
sha() { awk -v f="tugdb_${version}_$1.tar.gz" '$2 == f {print $1}' "$out/SHA256SUMS"; }
url="https://github.com/Williamug/tugdb/releases/download/$version"
cat > "$out/tugdb.rb" <<EOF
class Tugdb < Formula
  desc "Migrate MySQL and MariaDB databases between servers, verified row by row"
  homepage "https://github.com/Williamug/tugdb"
  license "Apache-2.0"
  version "${version#v}"

  on_macos do
    on_arm do
      url "$url/tugdb_${version}_darwin_arm64.tar.gz"
      sha256 "$(sha darwin_arm64)"
    end
    on_intel do
      url "$url/tugdb_${version}_darwin_amd64.tar.gz"
      sha256 "$(sha darwin_amd64)"
    end
  end
  on_linux do
    on_arm do
      url "$url/tugdb_${version}_linux_arm64.tar.gz"
      sha256 "$(sha linux_arm64)"
    end
    on_intel do
      url "$url/tugdb_${version}_linux_amd64.tar.gz"
      sha256 "$(sha linux_amd64)"
    end
  end

  def install
    libexec.install Dir["tug*"]
    bin.install_symlink libexec/"tug"
  end

  test do
    assert_match "TugDB $version", shell_output("#{bin}/tug version")
  end
end
EOF
echo "Checksums: $out/SHA256SUMS"
echo "Homebrew formula: $out/tugdb.rb"
