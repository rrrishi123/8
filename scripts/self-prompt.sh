#!/usr/bin/env bash
# self-prompt.sh — ledger autonomy loop. NO model.
#
# The intelligence is the agent's own forward planning: while doing step n-1,
# a Claude Code agent plans step n and appends it as ONE line to its own
# ledger at ~/.8/ledger/<pane>.txt. This loop, when the pane is IDLE, pops the
# oldest queued line and sends it back into the pane.
#
# If the ledger is EMPTY, the agent is not left silent — it gets a default
# self-check nudge (did you plan ahead / what were you doing / how have things
# changed / glance at your siblings) so the fleet never stops flowing. The
# agent then does the next useful thing and re-queues. Idle-gated — never
# interrupts a live turn.
#
# One pass per invocation. Loop:  while true; do self-prompt.sh; sleep 240; done
set -uo pipefail
LEDGER="${LEDGER_DIR:-${EIGHT_HOME:-$HOME/.8}/ledger}"
PANES="${SELF_PROMPT_PANES:-%8 %9 %10 %11}"
SPEC="$HOME/Desktop/repos/flutter-kaleidoscope/specimen"
# idle — safe to inject ONLY when the pane is (a) not generating, (b) has NO
# composed-but-unsent text, and (c) is not changing (mid-keystroke). The old
# check tested only (a), so a nudge landed in the middle of the operator typing
# — including during a THINKING PAUSE, where the pane is stable but the prompt
# still holds unsent text. Claude Code's empty prompt is "❯ " (marker + space,
# nothing after); "❯ <text>" is unsent input.
idle() {
  local s1 s2 line rest
  s1=$(tmux capture-pane -t "$1" -p 2>/dev/null)
  echo "$s1" | grep -q 'esc to interrupt' && return 1                 # (a) generating
  line=$(echo "$s1" | grep '^❯' | tail -1)
  rest=$(printf '%s' "$line" | sed 's/^❯[[:space:]]*//')
  # (b) a REAL composed-but-unsent draft -> defer. But Claude Code renders grey
  # PLACEHDERS in the same prompt ("Press up to edit queued messages", "Try …")
  # which capture-pane -p can't distinguish by colour — exclude the known ones so
  # a placeholder doesn't false-defer the whole loop (the over-correction bug).
  case "$rest" in
    ""|"Press up to edit"*|"Try "*|"⏎"*) : ;;  # empty or a placeholder -> safe
    *) return 1 ;;                             # real unsent text -> never type on top of it
  esac
  sleep 1.2
  s2=$(tmux capture-pane -t "$1" -p 2>/dev/null)
  echo "$s2" | grep -q 'esc to interrupt' && return 1
  [ "$s1" != "$s2" ] && return 1                                      # (c) changed between samples -> actively typing
  return 0
}
# plan/usage-limit gate: while a pane shows a limit/reset state, back off (don't
# spam). The 240s poll keeps checking; once the ~4h limit window clears, the next
# pass delivers its next line automatically — the fleet self-resumes on reset.
# limited — trust the WITNESS, not the pane text. The old check grepped the pane for
# 'usage limit'/'rate limit'/'resets at' ANYWHERE on screen, so a pane merely
# DISCUSSING limits (this conductor, all session) false-flagged as plan-limited and
# backed off forever. The self-prompt panes are all claude (one mac account), so the
# real signal is /budget's claude-gated verdict — the same source the phase gate trusts.
limited() { curl -s -m3 http://127.0.0.1:7070/budget 2>/dev/null | grep -o '"gated":[a-z]*' | head -1 | grep -q true; }

mkdir -p "$LEDGER"

# load backpressure: don't add fleet work while the machine is thrashing.
# Several panes each firing a heavy render/build at once spikes load into the
# 100s on a 10-core box and STARVES everything (wedged Blender renders, etc.).
# When 1-min load exceeds the cap, back off the whole pass; the 240s cadence
# re-checks and resumes automatically once the machine recovers.
LOAD1=$(uptime | awk '{print int($(NF-2))}')
LOAD_CAP="${SELF_PROMPT_LOAD_CAP:-30}"
if [ "${LOAD1:-0}" -gt "$LOAD_CAP" ]; then
  echo "$(date +%H:%M) load ${LOAD1} > ${LOAD_CAP} — backing off ALL panes (thrash guard; auto-resumes when load drops)"
  exit 0
fi

# BUDGET gate (2026-09-16): the fleet self-drives ONLY while the 5h window is in
# RESEARCH phase (<50%, /budget's own verdict). Above the ceiling it CONSERVES —
# the loop backs off every pane and auto-resumes when the window resets. This is
# the operator's rule: "keep doing work while 5h<50%; decide it yourself."
PHASE=$(curl -s -m3 http://127.0.0.1:7070/budget 2>/dev/null | grep -o '"phase":"[a-z]*"' | head -1 | cut -d\" -f4)
if [ "$PHASE" = "conserve" ]; then
  echo "$(date +%H:%M) budget CONSERVE (5h >= ceiling) — backing off ALL panes; auto-resumes at reset"
  exit 0
fi

for p in $PANES; do
  # hold gate: a pane that has drained its queue and is legitimately waiting on
  # a HUMAN decision drops a $p.hold marker. Skip it — don't self-nag every
  # cycle (that just burns tokens re-verifying a settled state). Real human
  # messages still reach the pane directly; only the loop's auto-nudge is
  # suppressed. The pane (or the human) removes the marker to resume flowing.
  if [ -f "$LEDGER/$p.hold" ]; then
    echo "$(date +%H:%M) $p on HOLD ($(head -c 80 "$LEDGER/$p.hold" 2>/dev/null)) — skip; rm the marker to resume"
    continue
  fi
  # DEFER + THRESHOLD: while the pane is being typed into (or holds a real unsent
  # draft) we defer — but not forever. Count consecutive defers per pane; once it
  # passes DEFER_CAP (~passes), send anyway so a long compose / left draft can't
  # starve the loop (the operator's rule: defer while typing, send after a
  # threshold). A settled pane resets the counter.
  DEFER_CAP="${SELF_PROMPT_DEFER_CAP:-3}"
  dc="$LEDGER/$p.defers"
  if idle "$p"; then
    rm -f "$dc"
  else
    n=$(( $(cat "$dc" 2>/dev/null || echo 0) + 1 ))
    echo "$n" > "$dc"
    if [ "$n" -lt "$DEFER_CAP" ]; then
      echo "$(date +%H:%M) $p being typed/unsent — defer ($n/$DEFER_CAP)"; continue
    fi
    # THRESHOLD reached — a LEFT/forgotten draft must not starve the loop. But
    # never type over someone ACTIVELY typing: the DEFER_CAP once fired a nudge
    # straight through a long compose/thinking pause (2026-10-05). Re-sample: if
    # the pane is still CHANGING (or generating), the operator is mid-compose —
    # hold the counter at the cap and keep deferring, no matter how long it takes.
    # Only send-anyway for a STABLE unsent draft (truly left behind).
    a=$(tmux capture-pane -t "$p" -p 2>/dev/null); sleep 1.2; b=$(tmux capture-pane -t "$p" -p 2>/dev/null)
    if [ "$a" != "$b" ] || printf '%s' "$b" | grep -q 'esc to interrupt'; then
      echo "$DEFER_CAP" > "$dc"   # hold at cap; active typing must never trip the threshold
      echo "$(date +%H:%M) $p actively typing at threshold — keep deferring (not sending over live input)"; continue
    fi
    echo "$(date +%H:%M) $p stable unsent draft after $n defers — sending anyway (threshold)"; rm -f "$dc"
  fi
  limited "$p" && { echo "$(date +%H:%M) $p plan-limited — backing off (auto-resumes on reset)"; continue; }
  # The nudge FIFO is a SEPARATE file from the inscription ledger. $p.txt is the
  # append-only inscription log (witnessed progress); popping its head fed days-old
  # inscriptions back as stale "do next" nudges AND destroyed the log line by line
  # (2026-10-12). The plan-queue the agent appends its next step to is $p.plan.
  f="$LEDGER/$p.plan"
  if [ -s "$f" ]; then
    next=$(head -1 "$f")
    tail -n +2 "$f" > "$f.tmp" 2>/dev/null && mv "$f.tmp" "$f"   # pop delivered line
    src="ledger"
  else
    # empty ledger -> default self-check so the agent never goes silent
    next="Self-check (plan ahead): what were you doing, and how have things changed since? Use http-mcp (never curl) to read 127.0.0.1:7070/work/by-pane and 127.0.0.1:7070/budget, skim your own recent work and your siblings' panes, then do OR dispatch the single next useful step toward the NEXT RELEASE per 8/docs/branch-and-release-convention.md (work on next -> PR next->main with ci.yml + fleet gate green -> tag v0.0.x) and the conductor's standing NEXT-RELEASE item (#9488 today); never re-open the closed v0.0.2 audit — see #3782 and contract/trace/reqRec-mapping.md (D1). Append your next planned step as one line to $f — that file is the nudge FIFO (~/.8/ledger/<pane>.plan since 62ba019; the inscription ledger <pane>.txt is separate). You have autonomy while 5h<50%."
    src="nudge"
  fi
  [ -z "${next// /}" ] && continue
  epoch=$(date +%s)
  tagged="[8-loop #$epoch · $src] $next"
  echo "$(date +%H:%M) $p [$src] <- ${next:0:110}"
  tmux send-keys -t "$p" "$tagged"; sleep 0.3; tmux send-keys -t "$p" Enter
done
