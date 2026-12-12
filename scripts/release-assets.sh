#!/usr/bin/env bash
# release-assets.sh — prebuilt binaries for the four arms, so a host installs the
# four-system WITHOUT a Go toolchain (the first lesson of running it on a leased
# ubuntu desktop: 57 MB of toolchain for 10 MB of binaries). Pure Go, CGO off, so
# every target cross-builds from one mac/linux box.
#
#   scripts/release-assets.sh <version>                 # DRY-RUN: clone each arm at tag <version>, build matrix into dist/<version>/
#   scripts/release-assets.sh <version> --ref next      # build from a branch instead of the tag (pre-cut rehearsal)
#   scripts/release-assets.sh <version> --local <ROOT>  # build from local checkouts ROOT/{8,http-mcp,pilot,adapters} (rehearsal, offline)
#   RISHI_GO=<version> scripts/release-assets.sh <version> --upload   # also `gh release upload` to each arm's Release <version>
#
# Upload is OUTWARD and gated exactly like cut-release.sh: it needs --upload AND
# RISHI_GO equal to the version being shipped. Everything else is local and safe.
# TARGETS="linux/amd64 darwin/arm64" narrows the matrix (default: 4 targets).
set -euo pipefail

VER="${1:?usage: release-assets.sh <version> [--ref <ref>] [--local <ROOT>] [--upload]}"; shift
REF="$VER"; LOCAL=""; UPLOAD=0
while [ $# -gt 0 ]; do
  case "$1" in
    --ref) REF="$2"; shift 2 ;;
    --local) LOCAL="$2"; shift 2 ;;
    --upload) UPLOAD=1; shift ;;
    *) echo "unknown arg: $1" >&2; exit 2 ;;
  esac
done
OWNER="${OWNER:-rrrishi123}"
TARGETS="${TARGETS:-linux/amd64 linux/arm64 darwin/arm64 darwin/amd64}"
HERE="$(cd "$(dirname "$0")/.." && pwd)"
DIST="$HERE/dist/$VER"; mkdir -p "$DIST"
WORK="$(mktemp -d)"; trap 'rm -rf "$WORK"' EXIT

# arm -> "name=path/to/main [name=path ...]" (module-relative; the collector is a
# nested module). A function, not an associative array: macOS ships bash 3.2.
mains_of() {
  case "$1" in
    8)        echo "collector=collector" ;;
    http-mcp) echo "eight=./cmd/eight http-mcp=./cmd/mcp wire=./cmd/wire channel=./cmd/channel" ;;
    pilot)    echo "pilot=. castle=./cmd/castle" ;;
    adapters) echo "browser=./browser/cmd/browser gitbroker=./gitbroker/cmd/gitbroker" ;;
    *) echo "unknown arm $1" >&2; return 1 ;;
  esac
}
ARMS="8 http-mcp pilot adapters"

src_of() { # arm -> checkout dir at $REF
  local arm="$1"
  if [ -n "$LOCAL" ]; then echo "$LOCAL/$arm"; return; fi
  local d="$WORK/$arm"
  [ -d "$d" ] || git clone -q --depth 1 -b "$REF" "https://github.com/$OWNER/$arm.git" "$d" >/dev/null
  echo "$d"
}

build_one() { # arm name mainpath os arch
  local arm="$1" name="$2" main="$3" os="$4" arch="$5"
  local src; src="$(src_of "$arm")"
  local sha; sha="$(git -C "$src" rev-parse --short HEAD 2>/dev/null || echo unknown)"
  local out="$DIST/$arm/${name}-${os}-${arch}"; mkdir -p "$DIST/$arm"
  local ld="-s -w"
  [ "$arm" = "8" ] && ld="$ld -X main.buildSHA=$sha"
  if [ "$arm" = "8" ]; then
    (cd "$src/collector" && GOOS="$os" GOARCH="$arch" CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags "$ld" -o "$out" .)
  else
    (cd "$src" && GOOS="$os" GOARCH="$arch" CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags "$ld" -o "$out" "$main")
  fi
  echo "  built $arm/${name}-${os}-${arch} @$sha"
}

echo "release-assets $VER (ref=$REF${LOCAL:+, local=$LOCAL}) targets: $TARGETS"
for arm in $ARMS; do
  for pair in $(mains_of "$arm"); do
    name="${pair%%=*}"; main="${pair#*=}"
    for t in $TARGETS; do build_one "$arm" "$name" "$main" "${t%/*}" "${t#*/}"; done
  done
  (cd "$DIST/$arm" && shasum -a 256 -- *-* > SHA256SUMS && echo "  $arm: $(wc -l < SHA256SUMS | tr -d ' ') assets, SHA256SUMS written")
done
echo "dist: $DIST"

if [ "$UPLOAD" = 1 ]; then
  if [ "${RISHI_GO:-}" != "$VER" ]; then
    echo "UPLOAD REFUSED: RISHI_GO is not '$VER' — the release upload is outward and waits for Rishi's word (same gate as cut-release.sh)." >&2
    exit 3
  fi
  for arm in $ARMS; do
    echo "  [$arm] gh release upload $VER"
    (cd "$DIST/$arm" && gh release upload "$VER" --repo "$OWNER/$arm" --clobber -- *-* SHA256SUMS)
  done
fi
