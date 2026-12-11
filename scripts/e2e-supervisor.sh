#!/usr/bin/env bash
# DISABLED (hard rule): this script copied ~/.claude/.credentials.json into
# an isolated HOME. A claude there refreshes the OAuth token, which rotates
# the refresh token and logs the user out. Never run real claude with copied
# credentials; use the fake claude (scripts/e2e.sh). It fails closed.
echo "$0 is disabled: it copied Claude credentials. Use scripts/e2e.sh (fake claude)." >&2
exit 1
# Real end-to-end check of supervised agent panes with Claude Code (default
# model: haiku), in an isolated HOME and the `sbtest` herdr session:
#
#   1. the human's chat to god is answered in god's own pane;
#   2. /exit in god's pane resumes the same session (it remembers a word);
#   3. /exit then q quits for real: god goes offline;
#   4. a chat to the offline god starts it again, resumed, and it answers
#      (and a chat sent while the supervisor restarts it opens no second god);
#   5. agent-to-agent hive mail still works (god's request, alice's done).
#
#   scripts/e2e-supervisor.sh run     set up, run, print PASS/FAIL per check
#   scripts/e2e-supervisor.sh clean   stop the session and delete the HOME
#
# The Claude login is COPIED (mode 600) into the isolated HOME, like
# scripts/e2e-real.sh. Only if the isolated copy refreshed the login is it
# written back to ~/.claude/.credentials.json (the refresh rotates the token).
set -uo pipefail
R=$(cd "$(dirname "$0")/.." && pwd)
export SBTEST_HOME=${SBTEST_HOME:-/tmp/sbhome-sup}
MODEL=${MODEL:-haiku}
REALHOME=$HOME
D=$SBTEST_HOME/demo
ts() { date +%T; }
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
  rm -rf "$SBTEST_HOME"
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

bash "$R/scripts/sbtest.sh" up >/dev/null
eval "$(bash "$R/scripts/sbtest.sh" env)"
H() { herdr --session sbtest "$@"; }
H plugin link "$R" >/dev/null
SB=$R/bin/sb
HIVE=$SBTEST_HOME/.local/state/scranton-branch-herdr/sbtest/hive
fails=0
check() { if [ "$2" = ok ]; then echo "$(ts) PASS $1"; else echo "$(ts) FAIL $1 ($2)"; fails=$((fails+1)); fi; }
read_god() { H agent read god --source recent-unwrapped --lines 200 2>/dev/null; }
# wait_text <regex> <seconds>: god's pane shows regex
wait_text() { local end=$(( $(date +%s) + $2 )); while [ "$(date +%s)" -lt $end ]; do read_god | grep -Eq "$1" && return 0; sleep 2; done; return 1; }
god_live() { H agent get god >/dev/null 2>&1; }
wait_live() { local end=$(( $(date +%s) + $1 )); while [ "$(date +%s)" -lt $end ]; do god_live && return 0; sleep 1; done; return 1; }
wait_dead() { local end=$(( $(date +%s) + $1 )); while [ "$(date +%s)" -lt $end ]; do god_live || return 0; sleep 1; done; return 1; }
god_pane() { H agent get god 2>/dev/null | python3 -c 'import json,sys; print(json.load(sys.stdin)["result"]["agent"]["pane_id"])' 2>/dev/null; }

echo "$(ts) start god ($MODEL)"
(cd "$D" && $SB orchestrator --auto --model "$MODEL" --cwd "$D")
H agent wait god --timeout 60000 >/dev/null 2>&1 || true

echo "$(ts) 1. human chat to god"
$SB send god "Remember the code word ZEBRA-71. Reply only with the word ACK, one space, then the code word."
H agent wait god --timeout 90000 >/dev/null 2>&1
wait_text 'ACK ZEBRA-71' 60 && r=ok || r="no ACK in god's pane"
check "chat answered in god's pane" "$r"
grep -q '"kind":"msg".*"from":"human"' "$HIVE/log.jsonl" 2>/dev/null && check "chat is not hive mail" "a msg from human was filed" || check "chat is not hive mail" ok

echo "$(ts) 2. /exit resumes"
P1=$(god_pane)
H agent prompt god "/exit" >/dev/null 2>&1
sleep 6
wait_live 60 && H agent wait god --timeout 60000 >/dev/null 2>&1
P2=$(god_pane)
[ -n "$P2" ] && [ "$P1" = "$P2" ] && r=ok || r="pane $P1 -> ${P2:-none}"
check "god back in the same pane after /exit" "$r"
$SB send god "What was the code word? Reply only with the word WORD, one space, then the code word."
H agent wait god --timeout 90000 >/dev/null 2>&1
wait_text 'WORD ZEBRA-71' 60 && r=ok || r="did not remember"
check "resumed session remembers" "$r"

echo "$(ts) 2b. chat while the supervisor is restarting it"
H agent prompt god "/exit" >/dev/null 2>&1
sleep 1
$SB send god "Reply only with the word AGAIN, one space, then the code word."
H agent wait god --timeout 90000 >/dev/null 2>&1
wait_text 'AGAIN ZEBRA-71' 60 && r=ok || r="no AGAIN reply"
n=$(pgrep -fc "sb run --hive $HIVE god")
[ "$r" = ok ] && [ "$n" = 1 ] && [ "$(god_pane)" = "$P1" ] || r="$r; supervisors=$n pane=$(god_pane)"
check "no second god; message typed after the restart" "$r"

echo "$(ts) 3. /exit then q quits"
H agent prompt god "/exit" >/dev/null 2>&1
wait_dead 20
end=$(( $(date +%s) + 20 ))
while [ "$(date +%s)" -lt $end ]; do H pane read "$P1" --source visible --lines 3 2>/dev/null | grep -q 'really quit' && break; sleep 0.2; done
H pane send-keys "$P1" q >/dev/null 2>&1
sleep 5
n=$(pgrep -fc "sb run --hive $HIVE god")
! god_live && [ "$n" = 0 ] && r=ok || r="live=$(god_live && echo y || echo n) supervisors=$n"
check "q leaves god offline" "$r"

echo "$(ts) 4. chat to offline god revives it"
$SB send god "You were restarted. Reply only with the word BACK, one space, then the code word."
H agent wait god --timeout 90000 >/dev/null 2>&1
wait_text 'BACK ZEBRA-71' 90 && r=ok || r="no BACK reply"
n=$(pgrep -fc "sb run --hive $HIVE god")
[ "$n" = 1 ] || r="$r; supervisors=$n"
check "offline god revived, resumed and answered" "$r"

echo "$(ts) 5. agent-to-agent mail"
(cd "$D" && $SB hire alice --role implementer --model "$MODEL" --auto --cwd "$D")
H agent wait alice --timeout 60000 >/dev/null 2>&1
$SB send alice --from god --subject "ping" "Reply to this message with hive_reply act=done and body: pong. Do nothing else." >/dev/null
end=$(( $(date +%s) + 150 )); r="no done from alice"
while [ "$(date +%s)" -lt $end ]; do
  grep '"kind":"msg"' "$HIVE/log.jsonl" | grep '"from":"alice"' | grep -q '"act":"done"' && { r=ok; break; }
  sleep 3
done
check "alice answers god's mail with done" "$r"

echo "== log kinds"; python3 -c 'import json,sys,collections; print(dict(collections.Counter(json.loads(l).get("kind") for l in open(sys.argv[1]))))' "$HIVE/log.jsonl"
echo "== god pane (tail)"; read_god | tail -25
echo "fails: $fails"
exit $fails
