#!/usr/bin/env bash
# build.sh — the canonical build for 8. ONE bundled binary: collector/collector,
# the witness/panopticon. It also carries the `up` (bring-up) and `watch`
# (supervision) subcommands (#279), so the single binary boots and guards itself
# on any host. (#320: `up`/`watch` are the PORTABLE boot, not yet full parity —
# they start the collector bare, without -brokers/-gecko wiring or the cockpit;
# scripts/up.sh + watchdog.sh remain the full boot on the mac host, stamped so.)
#
# REPRODUCIBLE (#10638 / ring #10642 #10645 #10646 #10647): the same commit built
# by anyone, anywhere, with the toolchain pinned in collector/go.mod yields the
# SAME bytes — so a build sha can be checked against the binary, not just read
# off it. What makes it so, and what used to break it:
#   CGO_ENABLED=0   pure Go (modernc sqlite needs no cgo); cgo linked the host libc
#   -trimpath       no absolute source paths embedded (they differed per user)
#   -buildvcs=false no vcs.time/vcs.modified stamp (differed per checkout)
#   -s -w           no symbol/DWARF tables (host-tool dependent); buildinfo stays
#   go.mod toolchain line  the compiler version is part of the recipe
# The stamp is ONE commit sha. A DIRTY tree is refused unless you say so
# (BUILD_SHA=<label> for a conscious provenance label, or ALLOW_DIRTY=1 which
# stamps <sha>-dirty) — a composite "-local" label is an act, never an accident.
set -euo pipefail
root="$(cd "$(dirname "$0")" && pwd)"
cd "$root/collector"
if [ -z "${BUILD_SHA:-}" ]; then
  sha="$(git -C "$root" rev-parse HEAD 2>/dev/null || echo unknown)"
  if [ "$sha" != unknown ] && [ -n "$(git -C "$root" status --porcelain --untracked-files=no 2>/dev/null)" ]; then
    if [ "${ALLOW_DIRTY:-0}" = 1 ]; then
      sha="$sha-dirty"
      echo "build.sh: WARNING dirty tree — stamping $sha (ALLOW_DIRTY=1)" >&2
    else
      echo "build.sh: REFUSED — the tree has uncommitted changes, so no commit sha describes this binary." >&2
      echo "          commit or stash them, or say so: ALLOW_DIRTY=1 (stamps <sha>-dirty) or BUILD_SHA=<label>." >&2
      exit 3
    fi
  fi
else
  sha="$BUILD_SHA" # build-runtime.sh copies source WITHOUT .git and passes it explicitly
fi
CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags "-s -w -X main.buildSHA=$sha" -o collector .
echo "built: $root/collector/collector  (sha $sha, $(shasum -a 256 collector | cut -c1-16)…)"
echo "  serve:  ./collector -listen :7070 ...   (the panopticon)"
echo "  boot:   ./collector up                  (discover substrate + start bodies, degrade if absent)"
echo "  guard:  ./collector watch               (revive the collector if it dies)"
