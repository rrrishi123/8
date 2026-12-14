#!/usr/bin/env bash
# packaging/nfpm/build-packages.sh — native packages for the 8 collector:
# .deb (Debian/Ubuntu), .apk (Alpine), .rpm (Fedora/RHEL), for linux/amd64 + arm64.
#
# The binary is release-assets.sh's artifact for arm 8: a static Go build
# (CGO_ENABLED=0 -trimpath -buildvcs=false) stamped with -X main.buildSHA, so a
# packaged collector self-attests its build on /peers and /health instead of
# "unstamped". nfpm (https://nfpm.goreleaser.com) does the packaging; one config
# serves all three formats.
#
# Usage:  packaging/nfpm/build-packages.sh <version> [<prerelease>] [--sha <sha>]
#         packaging/nfpm/build-packages.sh 0.0.5                 # at a tag
#         packaging/nfpm/build-packages.sh 0.0.5 pre0aa59fb      # pre-tag check build
# Needs: go (go.mod pins the toolchain), nfpm (brew install nfpm / go install
#        github.com/goreleaser/nfpm/v2/cmd/nfpm@latest).
# Output: dist/packages/<version>/eight-collector_*.{deb,apk,rpm} + SHA256SUMS.
set -euo pipefail
VER="${1:?usage: build-packages.sh <version> [<prerelease>] [--sha <sha>]}"; shift
PRE=""; SHA=""
while [ $# -gt 0 ]; do
  case "$1" in
    --sha) SHA="$2"; shift 2 ;;
    *) PRE="$1"; shift ;;
  esac
done
command -v nfpm >/dev/null 2>&1 || { echo "nfpm not found (brew install nfpm)" >&2; exit 2; }
root="$(cd "$(dirname "$0")/../.." && pwd)"
here="$root/packaging/nfpm"
[ -n "$SHA" ] || SHA="$(git -C "$root" rev-parse --short HEAD 2>/dev/null || echo unknown)"
# Refuse a dirty tree unless told otherwise: the stamp must name real source (build.sh rule).
if [ -z "${ALLOW_DIRTY:-}" ] && [ -n "$(git -C "$root" status --porcelain 2>/dev/null)" ]; then
  echo "working tree is dirty; commit, stash, or ALLOW_DIRTY=1 (stamps ${SHA}-dirty)" >&2; exit 3
fi
[ -n "${ALLOW_DIRTY:-}" ] && [ -n "$(git -C "$root" status --porcelain 2>/dev/null)" ] && SHA="${SHA}-dirty"
out="$root/dist/packages/$VER"; mkdir -p "$out" "$here/dist"
for arch in amd64 arm64; do
  echo "== collector linux/$arch (buildSHA=$SHA)"
  (cd "$root/collector" && GOOS=linux GOARCH="$arch" CGO_ENABLED=0 \
     go build -trimpath -buildvcs=false -ldflags "-s -w -X main.buildSHA=$SHA" \
     -o "$here/dist/collector-linux-$arch" .)
  # nfpm expands ${VAR} in arch/version but NOT in contents[].src — and it packages a
  # symlink source AS a symlink — so copy the per-arch binary to the fixed name.
  cp -f "$here/dist/collector-linux-$arch" "$here/dist/collector-linux"
  for pk in deb apk rpm; do
    (cd "$here" && PKG_ARCH="$arch" PKG_VERSION="$VER" PKG_PRERELEASE="$PRE" \
       nfpm package --config nfpm.yaml --packager "$pk" --target "$out/")
  done
done
rm -f "$here/dist/collector-linux"
(cd "$out" && shasum -a 256 eight-collector* > SHA256SUMS && cat SHA256SUMS)
echo "packages in $out"
