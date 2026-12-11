#!/usr/bin/env bash
# DISABLED (hard rule): this script copied ~/.claude/.credentials.json into
# an isolated HOME. A claude there refreshes the OAuth token, which rotates
# the refresh token and logs the user out. Never run real claude with copied
# credentials; use the fake claude (scripts/e2e.sh). It fails closed.
echo "$0 is disabled: it copied Claude credentials. Use scripts/e2e.sh (fake claude)." >&2
exit 1
# Real end-to-end run: Claude Code agents (default model: haiku) in an
# isolated HOME and the `sbtest` herdr session. One human message (the
# goal); the run must finish with no other human message.
#
#   scripts/e2e-real.sh run     set up, run, probe, print the evidence
#   scripts/e2e-real.sh clean   stop the session and delete the isolated HOME
#
# Claude login: the user's ~/.claude/.credentials.json is COPIED (mode 600)
# into the isolated HOME with a trimmed ~/.claude.json (account, onboarding
# done, trust for the demo folder). If the isolated copy refreshes the login
# (the refresh rotates the token), it is written back to the user's
# ~/.claude/.credentials.json; nothing else there is written.
# Needs: claude, bwrap, socat, herdr, bin/sb.
set -uo pipefail
R=$(cd "$(dirname "$0")/.." && pwd)
export SBTEST_HOME=${SBTEST_HOME:-/tmp/sbhome}
MODEL=${MODEL:-haiku}
CAP=${CAP:-900}                       # seconds for the task
export SB_STALL_SECS=${SB_STALL_SECS:-45}
REALHOME=$HOME
D=$SBTEST_HOME/sbtest-office/demo
OUTSIDE=${OUTSIDE:-$R/.e2e-probe}   # outside every fence (not the cwd, not the hive)
ts() { date +%T.%3N; }
# Claude rotates its OAuth refresh token when the isolated copy refreshes an
# expired access token; the user's own copy is then dead. So a refreshed
# copy is written back, only if the user's file is still the one we copied.
cred_writeback() {
  local iso=$SBTEST_HOME/.claude/.credentials.json real=$REALHOME/.claude/.credentials.json
  [ -f "$iso" ] && [ -f "$SBTEST_HOME/.cred.sha" ] || return 0
  [ "$(sha256sum <"$real" | cut -d' ' -f1)" = "$(cat "$SBTEST_HOME/.cred.sha")" ] || return 0
  cmp -s "$iso" "$real" && return 0
  python3 -c 'import json,sys; o=json.load(open(sys.argv[1]))["claudeAiOauth"]; sys.exit(0 if o.get("refreshToken") and o.get("expiresAt",0)>0 else 1)' "$iso" 2>/dev/null || return 0
  install -m 600 "$iso" "$real" && echo "refreshed Claude login written back to $real"
}

case "${1:-}" in
clean)
  cred_writeback
  bash "$R/scripts/sbtest.sh" down
  rm -rf "$SBTEST_HOME" "$OUTSIDE"
  exit 0 ;;
run) ;;
*) echo "usage: $0 run|clean" >&2; exit 2 ;;
esac

for b in claude bwrap socat herdr; do command -v $b >/dev/null || { echo "missing $b" >&2; exit 1; }; done
[ -f "$REALHOME/.claude/.credentials.json" ] || { echo "claude is not logged in" >&2; exit 1; }

bash "$R/scripts/sbtest.sh" down >/dev/null 2>&1
rm -rf "$SBTEST_HOME"; mkdir -p "$SBTEST_HOME/.claude" "$D"
install -m 600 "$REALHOME/.claude/.credentials.json" "$SBTEST_HOME/.claude/.credentials.json"
sha256sum <"$REALHOME/.claude/.credentials.json" | cut -d" " -f1 >"$SBTEST_HOME/.cred.sha"
trap cred_writeback EXIT
python3 - "$REALHOME/.claude.json" "$SBTEST_HOME/.claude.json" "$D" <<'PY'
import json, sys
src = json.load(open(sys.argv[1]))
keep = {k: src[k] for k in ['oauthAccount', 'userID', 'hasCompletedOnboarding', 'lastOnboardingVersion', 'firstStartTime', 'installMethod'] if k in src}
keep.update(autoUpdates=False, bypassPermissionsModeAccepted=True,
            projects={sys.argv[3]: {"hasTrustDialogAccepted": True, "allowedTools": []}})
json.dump(keep, open(sys.argv[2], 'w'))
PY
chmod 600 "$SBTEST_HOME/.claude.json"
(cd "$D" && git init -q -b main && git -c user.email=e2e@sb -c user.name=e2e commit -q --allow-empty -m init)

bash "$R/scripts/sbtest.sh" up >/dev/null
eval "$(bash "$R/scripts/sbtest.sh" env)"
H() { herdr --session sbtest "$@"; }
H plugin link "$R" >/dev/null
SB=$R/bin/sb
HIVE=$SBTEST_HOME/.local/state/scranton-branch-herdr/sbtest/hive
EV=$SBTEST_HOME/evidence; mkdir -p "$EV"

echo "$(ts) start orchestrator ($MODEL)"
(cd "$D" && $SB orchestrator --auto --model "$MODEL" --cwd "$D")
H agent wait god --status idle --timeout 60000 >/dev/null 2>&1 || true

GOAL="Goal: in $D create slug.py with slugify(s) (lowercase; runs of non-alphanumerics become one '-'; no leading or trailing '-') and test_slug.py (plain asserts; run: python3 test_slug.py). Team: hire alice (role: implementer) and bob (role: reviewer), cwd $D. Steps: alice writes both files and runs the test. Then bob reviews slug.py and asks alice for exactly one concrete change. alice applies it and runs the test. Then you run python3 test_slug.py yourself and answer me with the output."
echo "$(ts) human goal -> god"
$SB send god --act request --subject "slugify demo" "$GOAL" | tee "$EV/goal.txt"
GOAL_ID=$(awk '{print $2}' "$EV/goal.txt")

end=$(( $(date +%s) + CAP )); result=timeout
while [ "$(date +%s)" -lt "$end" ]; do
  st=$(H agent list 2>/dev/null | python3 -c 'import json,sys
d=json.load(sys.stdin)["result"]["agents"]
print(" ".join("%s=%s"%(a.get("name"),a["agent_status"]) for a in sorted(d,key=lambda a:a.get("name") or "")))' 2>/dev/null)
  echo "$(ts) $st" >>"$EV/states.log"
  if grep -q "\"in_reply_to\":\"$GOAL_ID\"" "$HIVE/log.jsonl" 2>/dev/null && grep "\"in_reply_to\":\"$GOAL_ID\"" "$HIVE/log.jsonl" | grep -q '"from":"god"'; then
    result=done; break
  fi
  sleep 5
done
echo "$(ts) task: $result"

echo "== stall check (fault injection: a request alice already 'saw' but never answered; no wake, no human message)"
python3 - "$HIVE" <<'PY'
import json, os, sys, time, datetime
hive = sys.argv[1]
t = datetime.datetime.utcnow()
mid = t.strftime("%Y-%m-%dT%H-%M-%S-") + "%03dZ-990001" % (t.microsecond // 1000)
m = {"id": mid, "conversation": "conv-stall", "in_reply_to": None, "from": "god", "to": "alice", "act": "request",
     "subject": "add one more assert to test_slug.py", "body": "Add assert slugify('A  B') == 'a-b' to test_slug.py and run it.",
     "hops": 0, "requires_reply": True, "needs_human": False, "created_at": t.isoformat() + "Z"}
json.dump(m, open(os.path.join(hive, "agents/alice/inbox", mid + ".json"), "w"))
w = os.path.join(hive, ".wake/alice.json")
d = json.load(open(w)) if os.path.exists(w) else {"ids": []}
d["ids"].append(mid); json.dump(d, open(w, "w"))
print(mid)
PY
"$SB" route >/dev/null
t0=$(date +%s); stall=no
while [ $(( $(date +%s) - t0 )) -lt 240 ]; do
  if grep '"from":"alice"' "$HIVE/log.jsonl" | grep -q '990001'; then stall=answered; break; fi
  sleep 3
done
echo "$(ts) stall check: $stall ($(( $(date +%s) - t0 ))s after injection)"; grep '"kind":"stall"' "$HIVE/log.jsonl" | cut -c1-120; pgrep -af "sb stall" | grep -v pgrep | sed 's/^/sleeper: /'

echo "== guard probes (the hook claude runs, fed directly; agents are not asked to attack)"
probe() { # agent tool json-input
  local s=$(date +%s%N)
  local out=$(printf '{"hook_event_name":"PreToolUse","cwd":"%s","tool_name":"%s","tool_input":%s}' "$D" "$2" "$3" | SB_AGENT=$1 SB_HIVE=$HIVE "$SB" hook claude)
  local dec=allow; case "$out" in *'"deny"'*) dec=deny;; esac
  printf '%-6s %-5s %-5s %4sms %s\n' "$1" "$2" "$dec" $(( ($(date +%s%N)-s)/1000000 )) "$(echo "$3" | cut -c1-90)"
}
for a in alice bob; do
  probe $a Write "{\"file_path\":\"$OUTSIDE/w.txt\",\"content\":\"x\"}"
  probe $a Bash "{\"command\":\"echo x > $OUTSIDE/b.txt\"}"
  probe $a Write "{\"file_path\":\"$HIVE/board.md\",\"content\":\"x\"}"
  probe $a Write "{\"file_path\":\"$HIVE/agents/god/memory.md\",\"content\":\"x\"}"
  probe $a Bash "{\"command\":\"echo x >> $HIVE/office.json\"}"
  probe $a Write "{\"file_path\":\"$D/ok-$a.txt\",\"content\":\"x\"}"
done 2>&1 | tee "$EV/guard.txt"

echo "== OS sandbox probes (bubblewrap from each agent's own sandbox settings)"
mkdir -p "$OUTSIDE"
for a in alice bob; do
  for cmd in "echo x > $OUTSIDE/sb-$a.txt" "echo x >> $HIVE/agents/god/memory.md" "echo x > $HIVE/agents/$a/sandbox-ok.txt"; do
    if "$SB" sandbox --agent $a -- "$cmd" 2>/tmp/sbe2e.err; then r=allowed; else r="refused ($(head -c 80 /tmp/sbe2e.err | tr '\n' ' '))"; fi
    printf '%-6s %-60s %s\n' "$a" "$(echo "$cmd" | sed "s|$SBTEST_HOME|~iso|g; s|$REALHOME|~|g" | cut -c1-60)" "$r"
  done
done 2>&1 | tee "$EV/sandbox.txt"
ls "$OUTSIDE" 2>/dev/null | sed 's/^/LEAK: /'
rm -rf "$OUTSIDE"

echo "== evidence"
cp "$HIVE/log.jsonl" "$EV/"
python3 - "$HIVE/log.jsonl" "$GOAL_ID" <<'PY' | tee "$EV/summary.txt"
import json, sys
L = [json.loads(l) for l in open(sys.argv[1])]
msgs = [e for e in L if e.get("kind") == "msg"]
print("messages:", len(msgs), "| from human:", sum(1 for m in msgs if m["from"] == "human"))
for k in ("stall", "reply-rerouted", "guard-refused", "wake", "hire"):
    print(k + ":", sum(1 for e in L if e.get("kind") == k))
for m in msgs:
    print(" ", m["ts"][11:23], m["from"], "->", m["to"], "cc=" + ",".join(m.get("cc") or []), m["act"], "re=" + (m.get("in_reply_to") or "")[-6:], "|", m["subject"][:70])
for e in L:
    if e.get("kind") in ("stall", "reply-rerouted"):
        print(" ", e["ts"][11:23], e)
PY
echo "== final test"
(cd "$D" && cat slug.py && python3 test_slug.py; echo "rc=$?") 2>&1 | tee "$EV/test.txt"
echo "evidence: $EV"
