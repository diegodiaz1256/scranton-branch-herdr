#!/usr/bin/env bash
# End-to-end check of schedules, temps, archive requests, the office pause
# and task changes, in a herdr session and a HOME of its own, with the fake
# claude (see e2e.sh). About 3 minutes: the office clock runs on real time.
set -u # no pipefail: grep -q ends early and its writer gets SIGPIPE
R=$(cd "$(dirname "$0")/.." && pwd)
SB=$R/bin/sb
export SBTEST_SESSION=${SBTEST_SESSION:-sbauto$$} SBTEST_HOME=${SBTEST_HOME:-$(mktemp -d /tmp/sbauto.XXXXXX)}
S=$SBTEST_SESSION
[ -x "$R/testdata/fakeclaude/claude" ] || { echo "missing testdata/fakeclaude/claude" >&2; exit 2; }
TBIN="$SBTEST_HOME/bin"; mkdir -p "$TBIN"; ln -sf "$(command -v herdr)" "$TBIN/herdr"
export PATH="$R/testdata/fakeclaude:$TBIN:/usr/local/bin:/usr/bin:/bin"
[ "$(command -v claude)" = "$R/testdata/fakeclaude/claude" ] || { echo "claude does not resolve to the fake: $(command -v claude)" >&2; exit 2; }
bash "$R/scripts/sbtest.sh" up >/dev/null
eval "$(bash "$R/scripts/sbtest.sh" env)"
unset SB_OFFICE SB_HIVE
trap '$SB office close acme >/dev/null 2>&1; bash "$R/scripts/sbtest.sh" down >/dev/null; sleep 6; left=$(clocks); [ "$left" = 0 ] || echo "FAIL a clock outlived its office"' EXIT
PROJ=$(mktemp -d "$SBTEST_HOME/proj.XXXX"); cd "$PROJ"
git init -q && git -c user.name=t -c user.email=t@t commit -q --allow-empty -m init
# P <agent> <text>: herdr knows an agent of office acme as acme_<agent>
P() { local a="acme_$1"; shift; herdr --session "$S" agent wait "$a" --timeout 15000 >/dev/null 2>&1; herdr --session "$S" agent prompt "$a" "$@" >/dev/null 2>&1; sleep 3; }
fail=0; check() { if eval "$2"; then echo "ok   $1"; else echo "FAIL $1"; fail=1; fi; }
log() { echo "$SBTEST_HOME/fakeclaude-$1.log"; }
until_() { for _ in $(seq 1 "$1"); do eval "$2" && return 0; sleep 1; done; return 1; }
mail() { find "$H/agents/$1/inbox" -name '*.json' -exec cat {} +; }
# Only this run's clocks: the ones that hold its hive.
clocks() { local n=0 p; for p in $(pgrep -f 'sb schedule wake'); do tr '\0' '\n' <"/proc/$p/environ" 2>/dev/null | grep -q "^SB_HIVE=$H$" && n=$((n+1)); done; echo $n; }

U=; $SB sandbox | grep -q none && U=--unsafe-no-sandbox
H=nothing
$SB office new acme --project "$PROJ" >/dev/null
H=$(dirname "$(find "$SBTEST_HOME/.local/state" -name office.json | grep acme | head -1)")
$SB orchestrator $U >/dev/null; $SB hire jim --role dev $U >/dev/null
check "an office with nothing scheduled has no clock" "[ \"$(clocks)\" = 0 ]"

P god 'MCP temp_request {"objective":"write notes.md","id":"notes","name":"notes"}'
check "temp request waits for the human" "$SB hires list | grep -q '^worker-notes .*from god' && ! [ -d $H/agents/worker-notes ]"
$SB hires approve worker-notes >/dev/null
check "approved temp runs on its own branch" "git branch --list 'sb/worker-notes/work' | grep -q worker-notes && $SB temp list | grep -q '^worker-notes'"
# sb route stands for the plugin's event hook: the plugin is not linked here.
check "its job woke it" "until_ 15 '$SB route >/dev/null; grep -q \"PROMPT .hive mail.*notes\" $(log worker-notes)'"
for _ in 1 2 3; do $SB route >/dev/null; done; sleep 1
check "a temp at work: one clock, however many passes" "[ \"$(clocks)\" = 1 ]"
ID=$(grep -ho '"id": *"[^"]*"' "$H"/agents/worker-notes/inbox/*.json | head -1 | cut -d'"' -f4)
P worker-notes "MCP hive_reply {\"in_reply_to\":\"$ID\",\"body\":\"notes.md is ready\"}"
check "done: archived by the office, mail kept, branch kept" "until_ 75 '[ ! -d $H/agents/worker-notes ]' && ls -d $H/archive/worker-notes-* >/dev/null && git branch --list 'sb/worker-notes/work' | grep -q worker-notes"
check "god has the result" "mail god | grep -q 'notes.md is ready'"

P god 'MCP archive_request {"agent":"jim","reason":"no more work"}'
check "archive request waits for the human" "$SB hires list | grep -q '^jim .*ARCHIVE' && [ -d $H/agents/jim ]"
$SB hires reject jim "keep him" >/dev/null
check "rejected: jim stays, god is told" "[ -d $H/agents/jim ] && mail god | grep -q 'archive refused. jim'"

check "no temps, no schedules: the clock ended by itself" "until_ 10 '[ \$(clocks) = 0 ]'"
$SB schedule add "check the build" --to jim --at +1m --name build >/dev/null
check "a schedule starts the clock" "until_ 5 '[ \$(clocks) = 1 ]'"
$SB pause >/dev/null; $SB send jim --from god --subject "while paused" x >/dev/null; sleep 6
check "paused: no nudge, no clock" "! grep -q 'while paused' $(log jim) && [ \$(clocks) = 0 ]"
$SB send jim "hello from the human" >/dev/null
check "paused: the human's chat goes through" "until_ 10 'grep -q \"PROMPT hello from the human\" $(log jim)'"
$SB resume >/dev/null
check "resumed: the held mail arrives" "until_ 10 '$SB route >/dev/null; grep -q \"while paused\" $(log jim)'"
check "the clock runs the one-off, with no herdr event" "until_ 80 'grep -q \"PROMPT .hive mail.*build\" $(log jim)'"
for _ in 1 2 3 4; do $SB route >/dev/null & done; wait; sleep 6
check "once only" "[ \$(mail jim | grep -c '\"subject\": *\"build\"') = 1 ]"

printf '[{"id":"T1","title":"API","status":"doing","assignee":"jim"},{"id":"T2","title":"Docs","status":"done"}]' >"$H/tasks.json"
$SB task supersede T1 "API in Go" >/dev/null
check "supersede: old card cancelled, new one with jim" "$SB task list | grep -q '^T1 .*cancelled' && $SB task list | grep -q '^T1-v2 .*jim.*API in Go' && mail jim | grep -q 'Task replaced: T1'"
check "finished work is not taken back" "! $SB task cancel T2 2>/dev/null && $SB task list | grep -q '^T2 .*done'"
$SB pause jim >/dev/null; P jim "TOOL Write {\"file_path\":\"$PROJ/a.txt\"}"
check "a paused agent's tools are refused" "until_ 10 'grep -q \"Paused by the human\" $(log jim)'"
$SB resume jim >/dev/null

$SB schedule add "x" --to jim --every 1h >/dev/null; until_ 5 '[ $(clocks) = 1 ]'
$SB office close acme >/dev/null
check "closing the office ends its clock" "until_ 10 '[ \$(clocks) = 0 ]'"
exit $fail
