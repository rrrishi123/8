#!/usr/bin/env bash
# cut-release.sh — the v0.0.5 cut, GATED on grounded consensus, executed mechanically.
#
# Rishi delegated the cut to consensus ("take consensus instead of asking me").
# So this script does NOT cut on anyone's say-so. It cuts iff the consensus organ
# has self-closed the proposal on its Need distinct grounded agrees with zero
# standing disagree — the witness is the authority, not a person and not %6.
# Trust the gate, not the diff; here, trust the consensus, not the proposer.
#
# Gate (GREEN) requires the proposal workitem to be:
#   status == done  AND  flipped_by starts with "consensus:"
# which the ledger sets only when Need grounded agrees land and none disagree.
#
# On GREEN, for each arm in lockstep: FF main<-next, tag, push tag, GitHub Release.
# Safety: aborts if a tag already exists or main is not a fast-forward of next.
# Default is DRY-RUN (prints the plan + gate). Pass --execute to actually cut.
#
# Usage: scripts/cut-release.sh <version> <proposal_id> [--execute --authorized "<operator word>"] [collector_url]
#
# OUTWARD GATE (%7 #10277 fix 5): consensus GREEN decides READINESS. The push of immutable public
# tags, main and Releases is the one act the operator carved out for an explicit word. So --execute
# alone stops after GREEN+safety and PRINTS the per-arm commands; the pushes run only with
# --authorized "<the operator's word, quoted>", and that word is inscribed on the ledger as a
# record (X-8-Actor = the runner) BEFORE the first push, so the act is witnessed with its warrant.
#   scripts/cut-release.sh v0.0.5 9812            # dry-run, shows gate
#   scripts/cut-release.sh v0.0.5 9812 --execute  # cuts iff consensus GREEN
set -euo pipefail
VER="${1:?version e.g. v0.0.5}"; PROP="${2:?consensus proposal id}"
EXECUTE=0; AUTH=""; COLLECTOR="http://127.0.0.1:7070"
set -- "${@:3}"
while [ $# -gt 0 ]; do case "$1" in
  --execute) EXECUTE=1;;
  --authorized) shift; AUTH="${1:-}";;
  --authorized=*) AUTH="${1#--authorized=}";;
  http*) COLLECTOR="$1";;
  *) echo "unknown arg: $1"; exit 2;;
esac; shift; done
REPO_ROOT="${EIGHT_REPOS:-$HOME/Desktop/repos}"
ARMS=(8 http-mcp pilot adapters)
# repo == rrrishi123/<arm> for all four; no assoc array (macOS /bin/bash is 3.2, no `declare -A`).
gh_repo() { echo "rrrishi123/$1"; }

# --- consensus gate (grounded; the organ self-closed the proposal or it did not) ---
gate=$(curl -s -H "X-8-Actor: cut-release.sh ${EIGHT_ACTOR:-$USER}" "$COLLECTOR/work" | PROP="$PROP" python3 -I -c '
import sys,json,os,re
w=json.load(sys.stdin)["work"]; pid=int(os.environ["PROP"])
it=next((x for x in w if x.get("id")==pid),None)
if not it: print("MISSING - proposal not found"); sys.exit()
st=it.get("status"); fb=str(it.get("flipped_by") or it.get("flippedBy") or "")
need=it.get("need") or it.get("Need") or 0
try: need=int(need)
except (TypeError,ValueError): need=0
acks=it.get("acks") or it.get("Acks") or []
# #10150: do not trust the organ flip ALONE. Independently recount the vote math
# here, counting DISTINCT MINDS not ack-entries (the phantom-count #59 fixed in the
# organ) so a spurious flip without the grounded votes cannot cut. Canonical mind
# key mirrors ledger.go ackKey: a uuid hex run wins, else the bare %N pane token,
# else the lowered "by". Latest verdict per mind wins. This recount can only ever
# UNDERCOUNT agrees (fail-safe: refuses when unsure) and any disagree under any
# spelling keeps dis>0, so dis==0 is robust.
# philo #10281 (control run on item 9812, the phantom close #59 fixed, went GREEN here): a mind is
# the UNION of every identifier its spellings carry — every uuid / 8-hex run AND every %N token —
# unified with union-find (the collector sameMind semantics), latest verdict per root. With one
# identifier per spelling, "%12" and "%12 (7261eb6b-…)" were two minds and the six entries of 9812
# counted as six. Residual, stated: a spelling with NO id token at all (a bare name) stays its own
# root; that is why math_ok is ANDed with flip_ok (the organ owns the pane->uuid map), never alone.
parent={}
def find(x):
    parent.setdefault(x,x)
    while parent[x]!=x: parent[x]=parent[parent[x]]; x=parent[x]
    return x
def ids(by):
    s=(by or "").lower()
    out=set(re.findall(r"\b[0-9a-f]{8}\b",s))|set(re.findall(r"%\d+",s))
    return out or {s.strip()}
for a in acks:
    i=sorted(ids(a.get("by","")))
    for o in i[1:]: parent[find(i[0])]=find(o)
latest={}
for a in sorted(acks,key=lambda a:str(a.get("ts",""))):
    v=str(a.get("verdict",""))
    if not (v.startswith("agree") or v.startswith("disagree")): continue
    latest[find(sorted(ids(a.get("by","")))[0])]="agree" if v.startswith("agree") else "disagree"
roots={}
for k,v in latest.items(): roots[find(k)]=v
latest=roots
ag=sum(1 for v in latest.values() if v=="agree")
dis=sum(1 for v in latest.values() if v=="disagree")
flip_ok=(st=="done" and fb.startswith("consensus:"))
math_ok=(need>0 and ag>=need and dis==0)   # the direct assertion #10150 asked for
green=flip_ok and math_ok
print("%s status=%s flipped_by=%s distinct_agrees=%d disagrees=%d need=%d flip=%s math=%s"%(
    "GREEN" if green else "RED", st, fb or "-", ag, dis, need, flip_ok, math_ok))
')
echo "── cut-gate: proposal #$PROP for $VER ──"
echo "  consensus: $gate"
if [[ "$gate" != GREEN* ]]; then
  echo "  VERDICT: RED — not cutting. Consensus has not self-closed the proposal."
  echo "           (refutable: the ring lands its grounded agrees, the organ flips it, rerun.)"
  exit 1
fi

# --- release-gate T0 precondition (%7 #10264 path item 1): the read-only gate that already exists on
#     next asserts the tag is absent on every arm and the lockstep literals read $VER. RED there = no cut. ---
GATE_SH="$(cd "$(dirname "$0")" && pwd)/release-gate.sh"
[ -x "$GATE_SH" ] || { echo "  ABORT: $GATE_SH missing — the pre-cut gate is the precondition, not optional"; exit 2; }
ROOT="$REPO_ROOT" "$GATE_SH" "$VER" --pre || { echo "  ABORT: release-gate.sh $VER --pre is RED"; exit 2; }

# --- grounded pre-cut safety across all arms (before touching anything) ---
echo "── pre-cut safety (all arms must pass before any push) ──"
for arm in "${ARMS[@]}"; do
  cd "$REPO_ROOT/$arm"; git fetch origin --tags -q 2>/dev/null
  git merge-base --is-ancestor origin/main origin/next 2>/dev/null || { echo "  ABORT $arm: main is NOT a fast-forward of next"; exit 2; }
  git ls-remote --tags origin "$VER" 2>/dev/null | grep -q "refs/tags/$VER$" && { echo "  ABORT $arm: tag $VER already exists"; exit 2; }
  # the 8 arm ships a NESTED go module (collector/) — go install .../collector@$VER
  # needs the module-path tag collector/$VER or it 404s (this is exactly how v0.0.4 shipped broken).
  if [ "$arm" = "8" ]; then
    git ls-remote --tags origin "collector/$VER" 2>/dev/null | grep -q "refs/tags/collector/$VER$" && { echo "  ABORT $arm: nested tag collector/$VER already exists"; exit 2; }
    echo "  $arm: FF-able, no $VER and no collector/$VER tag — OK ($(git rev-parse --short origin/next))"
  else
    echo "  $arm: FF-able, no $VER tag — OK ($(git rev-parse --short origin/next))"
  fi
done

if [ "$EXECUTE" != "1" ]; then
  echo "── DRY-RUN (consensus GREEN, safety OK). Pass --execute to cut. Would run per arm: ──"
  for arm in "${ARMS[@]}"; do
    if [ "$arm" = "8" ]; then echo "  $arm: push next:main · tag $VER + nested collector/$VER · push both · gh release create $VER";
    else echo "  $arm: push next:main · tag $VER · push tag · gh release create $VER"; fi
  done
  exit 0
fi

# --- outward gate: the operator's explicit word, inscribed before the first push ---
if [ -z "$AUTH" ]; then
  echo "── consensus GREEN + safety OK, but NO --authorized word: not pushing. The outward step is the operator's. ──"
  echo "   Re-run with: scripts/cut-release.sh $VER $PROP --execute --authorized \"<operator's word, quoted>\""
  echo "   Per arm this would run:"
  for arm in "${ARMS[@]}"; do
    echo "     [$arm] git push origin origin/next:refs/heads/main · git push origin <sha>:refs/tags/$VER$([ "$arm" = 8 ] && echo " · <sha>:refs/tags/collector/$VER") · gh release create $VER"
  done
  exit 3
fi
ACTOR="cut-release.sh ${EIGHT_ACTOR:-$USER}"
inscribe=$(AUTH="$AUTH" VER="$VER" PROP="$PROP" ACTOR="$ACTOR" python3 -I -c '
import json,os,sys
print(json.dumps({"kind":"record","status":"done","by":os.environ["ACTOR"],
  "text":"[cut-release.sh] EXECUTING %s on consensus #%s GREEN under operator authorization, quoted: %s"%(os.environ["VER"],os.environ["PROP"],os.environ["AUTH"])}))')
curl -s -H "X-8-Actor: $ACTOR" -H 'Content-Type: application/json' -X POST "$COLLECTOR/work" -d "$inscribe" | grep -q '"ok":true' || { echo "  ABORT: could not inscribe the authorization on the ledger — an unwitnessed cut does not run"; exit 2; }

# --- execute the lockstep cut ---
echo "── EXECUTING cut $VER (consensus #$PROP GREEN, authorization inscribed) ──"
for arm in "${ARMS[@]}"; do
  cd "$REPO_ROOT/$arm"; sha=$(git rev-parse origin/next)
  echo "  [$arm] FF main -> $sha"; git push origin "origin/next:refs/heads/main" 2>&1 | tail -1
  # tags by REFSPEC: no local tag is created in the shared checkout, so a stale local tag from an
  # earlier aborted run cannot fail `git tag` under set -e and leave the lockstep half-cut (%8 #10271 fix 3)
  echo "  [$arm] tag $VER";        git push origin "$sha:refs/tags/$VER" 2>&1 | tail -1
  if [ "$arm" = "8" ]; then
    # nested go-module tag so `go install .../collector@$VER` resolves (the v0.0.4 break)
    echo "  [$arm] nested tag collector/$VER"; git push origin "$sha:refs/tags/collector/$VER" 2>&1 | tail -1
  fi
  echo "  [$arm] release";         gh release create "$VER" --repo "$(gh_repo "$arm")" --target "$sha" --title "$VER" --notes "four-system $VER — lockstep cut, consensus #$PROP" 2>&1 | tail -1
done
echo "── cut done. release-gate self-verifies on the landed tags. ──"
