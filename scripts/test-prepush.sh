#!/bin/bash
# test-prepush.sh — the leak guard (.githooks/pre-push) scans WHAT A PUSH ADDS.
# Builds throwaway repos, installs this tree's hook via core.hooksPath, and
# pushes real refs to a bare "origin" with a harmless deny token built at RUN
# time (the guard's home-path rule; assembled so this file itself never carries
# it — the guard would refuse this very script otherwise, as it did once).
# No private word is written anywhere.
#
#   1  a NEW branch of TWO commits whose FIRST commit adds the token  -> refused
#   2  a forced push (rebased) that keeps a token from before         -> refused
#   3  a forced push that REMOVES the token                            -> passes
#   4  a clean new branch and a clean update                           -> pass
#   5  a root commit pushed as a new branch, with the token            -> refused
#   6  commit MESSAGE trailers (#16): emoji-prefixed generated-with and
#      co-authored-by lines -> refused; an innocuous line -> passes
set -u
TOKEN="/Use""rs/x"   # == the home-path deny pattern at run time; split so the source does not match
HOOK_SRC="$(cd "$(dirname "$0")/.." && pwd)/.githooks/pre-push"
[ -x "$HOOK_SRC" ] || { echo "no hook at $HOOK_SRC"; exit 2; }
T=$(mktemp -d /tmp/prepush-test.XXXXXX); trap 'rm -rf "$T"' EXIT
G="git -c user.name=t -c user.email=t@t -c commit.gpgsign=false"
fail=0
mk() { # mk <name>: a work repo wired to a bare origin, hook installed
  git init -q --bare "$T/$1.git"; git init -q -b next "$T/$1"
  mkdir -p "$T/$1/.githooks"; cp "$HOOK_SRC" "$T/$1/.githooks/pre-push"; chmod +x "$T/$1/.githooks/pre-push"
  git -C "$T/$1" config core.hooksPath .githooks; git -C "$T/$1" remote add origin "$T/$1.git"
  echo base > "$T/$1/base.txt"; $G -C "$T/$1" add -A; $G -C "$T/$1" commit -qm base
  git -C "$T/$1" push -q origin next 2>/dev/null
}
push() { git -C "$T/$1" push "${@:2}" origin HEAD >/dev/null 2>&1; echo $?; }
check() { # check <label> <got> <want>
  if [ "$2" = "$3" ]; then echo "  ok   $1 (exit $2)"; else echo "  FAIL $1 (exit $2, want $3)"; fail=1; fi
}
echo "pre-push hook test, hook = $HOOK_SRC"
# 1: two-commit new branch, token in the FIRST commit
mk a; git -C "$T/a" switch -qc feat
echo "home=$TOKEN" > "$T/a/first.txt"; $G -C "$T/a" add -A; $G -C "$T/a" commit -qm first
echo clean > "$T/a/second.txt"; $G -C "$T/a" add -A; $G -C "$T/a" commit -qm second
check "1 new branch, token below the tip" "$(push a)" 1
# 2: forced push that keeps a token already on the remote branch
mk b; git -C "$T/b" switch -qc feat; echo "home=$TOKEN" > "$T/b/f.txt"; $G -C "$T/b" add -A; $G -C "$T/b" commit -qm leak
git -C "$T/b" push -q --no-verify origin HEAD 2>/dev/null     # the word reaches origin (simulating the old hook)
$G -C "$T/b" commit -q --amend -m "leak rebased"             # new sha, same content
check "2 forced push keeping the token" "$(push b --force-with-lease)" 1
# 3: forced push that removes the token
mk c; git -C "$T/c" switch -qc feat; echo "home=$TOKEN" > "$T/c/f.txt"; $G -C "$T/c" add -A; $G -C "$T/c" commit -qm leak
git -C "$T/c" push -q --no-verify origin HEAD 2>/dev/null
echo 'home=peerhost' > "$T/c/f.txt"; $G -C "$T/c" add -A; $G -C "$T/c" commit -q --amend -m fixed
check "3 forced push removing the token" "$(push c --force-with-lease)" 0
# 4: clean new branch, then a clean update
mk d; git -C "$T/d" switch -qc feat; echo clean > "$T/d/f.txt"; $G -C "$T/d" add -A; $G -C "$T/d" commit -qm clean
check "4a clean new branch" "$(push d)" 0
echo more > "$T/d/g.txt"; $G -C "$T/d" add -A; $G -C "$T/d" commit -qm more
check "4b clean update" "$(push d)" 0
# 5: root commit with the token pushed as a new branch (no base anywhere)
git init -q --bare "$T/e.git"; git init -q -b next "$T/e"; mkdir -p "$T/e/.githooks"; cp "$HOOK_SRC" "$T/e/.githooks/pre-push"; chmod +x "$T/e/.githooks/pre-push"
git -C "$T/e" config core.hooksPath .githooks; git -C "$T/e" remote add origin "$T/e.git"
echo "home=$TOKEN" > "$T/e/f.txt"; $G -C "$T/e" add -A; $G -C "$T/e" commit -qm root
check "5 root commit with the token" "$(push e)" 1
# 6: commit MESSAGE trailers (#16, higgs #11240): the lines are ASSEMBLED at run
# time so this file never carries one; the emoji-prefixed line is the canonical
# Claude Code footer that the anchored pattern used to miss.
EMOJI=$(printf '\xf0\x9f\xa4\x96'); GW="Generated with [Cl""aude Code](https://cl""aude.com/claude-code)"
CA="Co-Authored-By: Cl""aude <noreply@example.invalid>"
mk f; git -C "$T/f" switch -qc feat; echo clean > "$T/f/f.txt"; $G -C "$T/f" add -A
$G -C "$T/f" commit -qm "$(printf 'tidy\n\n%s %s' "$EMOJI" "$GW")"
check "6a message: emoji-prefixed generated-with line" "$(push f)" 1
mk g; git -C "$T/g" switch -qc feat; echo clean > "$T/g/f.txt"; $G -C "$T/g" add -A
$G -C "$T/g" commit -qm "$(printf 'tidy\n\n%s' "$CA")"
check "6b message: co-authored-by trailer" "$(push g)" 1
mk h; git -C "$T/h" switch -qc feat; echo clean > "$T/h/f.txt"; $G -C "$T/h" add -A
$G -C "$T/h" commit -qm "tidy: generated with care by the team"
check "6c message: innocuous generated-with, no model named" "$(push h)" 0
[ "$fail" = 0 ] && echo "ALL OK" || { echo "FAILURES"; exit 1; }
