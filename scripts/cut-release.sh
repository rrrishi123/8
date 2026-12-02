#!/usr/bin/env bash
# cut-release.sh — the v0.0.5 cut, GATED on grounded consensus, executed mechanically.
#
# Rishi delegated the cut to consensus ("take consensus instead of asking me").
# So this script does NOT cut on anyone's say-so. It cuts iff the consensus organ
# has self-closed the proposal on its Need distinct grounded agrees with zero
# standing disagree — the witness is the authority, not a person and not %6.
# Trust the gate, not the diff; here, trust the consensus, not the proposer.
#
# Gate (GREEN) requires BOTH (belt and braces, #10150):
#   (a) the organ self-closed it:  status == done AND flipped_by starts "consensus:"
#   (b) an independent recount:    distinct-mind agrees >= need AND disagrees == 0
#       (distinct per #59; if the proposal set need_grounded, only key-grounded agrees count, #62)
#
# On GREEN, precondition release-gate.sh $VER --pre must pass, then for each arm in
# lockstep: FF main<-next, push tag BY REFSPEC (no local tag state), GitHub Release.
# Safety: aborts if a tag already exists or main is not a fast-forward of next.
# Default is DRY-RUN (prints the plan + gate). --execute cuts, but ONLY with RISHI_GO=1
# in the env — the public-tag push is outward-immutable and waits for Rishi's word.
#
# Usage: scripts/cut-release.sh <version> <proposal_id> [--execute] [collector_url]
#   scripts/cut-release.sh v0.0.5 9812                     # dry-run, shows gate + plan
#   RISHI_GO=1 scripts/cut-release.sh v0.0.5 9812 --execute  # cuts iff GREEN and Rishi's go
set -euo pipefail
VER="${1:?version e.g. v0.0.5}"; PROP="${2:?consensus proposal id}"
EXECUTE=0; COLLECTOR="http://127.0.0.1:7070"
for a in "${@:3}"; do case "$a" in --execute) EXECUTE=1;; http*) COLLECTOR="$a";; esac; done
REPO_ROOT="${EIGHT_REPOS:-$HOME/Desktop/repos}"
ARMS=(8 http-mcp pilot adapters)
# repo == rrrishi123/<arm> for all four; no assoc array (macOS /bin/bash is 3.2, no `declare -A`).
gh_repo() { echo "rrrishi123/$1"; }

# --- consensus gate (grounded; the organ self-closed the proposal or it did not) ---
RUNNER="${USER:-runner}@$(hostname -s 2>/dev/null || echo host)"
gate=$(curl -s -H "X-8-Actor: cut-release.sh $RUNNER" "$COLLECTOR/work" | PROP="$PROP" python3 -c '
import sys,json,os,re
w=json.load(sys.stdin)["work"]; pid=int(os.environ["PROP"])
it=next((x for x in w if x.get("id")==pid),None)
if not it: print("MISSING - proposal not found"); sys.exit()
st=it.get("status"); fb=str(it.get("flipped_by") or it.get("flippedBy") or "")
need=it.get("need") or it.get("Need") or 0
try: need=int(need)
except (TypeError,ValueError): need=0
# #62: if the proposal OPTED IN to grounding (need_grounded), only agrees carrying a
# live ephemeral key count — mirroring the organ tallyGrounded. Else advisory (all count).
need_grounded=bool(it.get("need_grounded") or it.get("NeedGrounded"))
acks=it.get("acks") or it.get("Acks") or []
# #10150: do not trust the organ flip ALONE. Independently recount the vote math here,
# counting DISTINCT MINDS not ack-entries. philo #10281 (control run on item 9812, the phantom
# close #59 fixed, went GREEN with one identifier per spelling): a mind is the UNION of every
# identifier its spellings carry — every 8-hex run AND every %N token — unified with union-find
# (the collector sameMind semantics), latest verdict per root. "%12" and "%12 (7261eb6b-…)" are
# one mind, so the six entries of 9812 count as the four minds they were. Residual, stated: a
# spelling with NO id token at all stays its own root, which is why math_ok is ANDed with
# flip_ok (the organ owns the pane->uuid map) and never trusted alone.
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
    gr=bool(a.get("grounded") or a.get("Grounded"))
    if need_grounded and v.startswith("agree") and not gr:
        continue  # proposal requires a key-grounded agree; this one is ungrounded -> uncounted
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
print("%s status=%s flipped_by=%s distinct_agrees=%d disagrees=%d need=%d grounded_req=%s flip=%s math=%s"%(
    "GREEN" if green else "RED", st, fb or "-", ag, dis, need, need_grounded, flip_ok, math_ok))
')
echo "── cut-gate: proposal #$PROP for $VER ──"
echo "  consensus: $gate"
if [[ "$gate" != GREEN* ]]; then
  echo "  VERDICT: RED — not cutting. Consensus has not self-closed the proposal."
  echo "           (refutable: the ring lands its grounded agrees, the organ flips it, rerun.)"
  exit 1
fi

# --- precondition: release-gate --pre must pass BEFORE any arm work (%8 #10271 fix 2) ---
# the read-only gate asserts the tag is absent and the 5 version literals already read $VER.
GATE_SH="$REPO_ROOT/8/scripts/release-gate.sh"
if [ -x "$GATE_SH" ] || [ -f "$GATE_SH" ]; then
  echo "── precondition: release-gate.sh $VER --pre ──"
  if ! ROOT="$REPO_ROOT" sh "$GATE_SH" "$VER" --pre; then
    echo "  ABORT: release-gate --pre RED — $VER not coherent/pre-cut-clean. Fix the literals/tags first."
    exit 2
  fi
else
  echo "  ABORT: release-gate.sh not found at $GATE_SH (the precondition cannot be proven)"; exit 2
fi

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

# --- OUTWARD-IMMUTABLE boundary (%7 #10264 ground B, %8 #10271 boundary, Rishi's carve-out) ---
# Consensus may declare the release READY (inward). The push of immutable public tags +
# GitHub Releases is the ONE act the ring does not fire on its own standing — it needs
# Rishi's explicit word THIS session. The script enforces that structurally: --execute
# alone is not enough; it also requires RISHI_GO=1 in the environment, set by the human
# who carries the go. Without it we refuse even on GREEN.
if [ "${RISHI_GO:-}" != "1" ]; then
  echo "── REFUSING --execute: consensus is GREEN and READY, but the public-tag push is"
  echo "   outward-immutable (immutable Go-proxy tags + GitHub Releases). That waits for"
  echo "   Rishi's explicit word this session. Re-run with RISHI_GO=1 once you have it:"
  echo "     RISHI_GO=1 scripts/cut-release.sh $VER $PROP --execute"
  exit 3
fi

# --- execute the lockstep cut ---
echo "── EXECUTING cut $VER (consensus #$PROP GREEN, RISHI_GO set) ──"
for arm in "${ARMS[@]}"; do
  cd "$REPO_ROOT/$arm"; sha=$(git rev-parse origin/next)
  echo "  [$arm] FF main -> $sha"; git push origin "origin/next:refs/heads/main" 2>&1 | tail -1
  # push tags BY REFSPEC (%8 #10271 fix 3): no local `git tag` state in these shared
  # checkouts, so a stale local tag from an aborted run cannot fail set -e mid-lockstep.
  # The --pre check already proved the remote tag absent; refspec push is idempotent.
  echo "  [$arm] tag $VER";        git push origin "$sha:refs/tags/$VER" 2>&1 | tail -1
  if [ "$arm" = "8" ]; then
    # nested go-module tag so `go install .../collector@$VER` resolves (the v0.0.4 break)
    echo "  [$arm] nested tag collector/$VER"; git push origin "$sha:refs/tags/collector/$VER" 2>&1 | tail -1
  fi
  echo "  [$arm] release";         gh release create "$VER" --repo "$(gh_repo "$arm")" --target "$sha" --title "$VER" --notes "four-system $VER — lockstep cut, consensus #$PROP" 2>&1 | tail -1
done
echo "── cut done. release-gate self-verifies on the landed tags. ──"
