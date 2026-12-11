#!/usr/bin/env bash
# End to end for the cost ledger, the breaker and usage limits, against an
# isolated herdr server (its own HOME, session sbtest) with the fake claude
# (testdata/fakeclaude: it writes a transcript with usage, and `LIMIT n`
# shows a 429 notice for n seconds). No real agent CLI, no API key.
#   scripts/e2e-cost.sh            (needs go and herdr in PATH)
set -uo pipefail
R=$(cd "$(dirname "$0")/.." && pwd)
export SBTEST_HOME=${SBTEST_HOME:-/tmp/sbhome-cost}
SB=${SB:-$SBTEST_HOME/sbbin/sb}
mkdir -p "$(dirname "$SB")"
(cd "$R" && go build -o "$SB" ./cmd/sb) || { echo "build failed" >&2; exit 2; }
bash "$R/scripts/sbtest.sh" down >/dev/null
rm -rf "$SBTEST_HOME/.local/state/scranton-branch-herdr" "$SBTEST_HOME/.claude" "$SBTEST_HOME"/fakeclaude-*.log
TBIN="$SBTEST_HOME/bin"; mkdir -p "$TBIN"; ln -sf "$(command -v herdr)" "$TBIN/herdr"
export PATH="$R/testdata/fakeclaude:$TBIN:/usr/local/bin:/usr/bin:/bin"
[ "$(command -v claude)" = "$R/testdata/fakeclaude/claude" ] || { echo "claude does not resolve to the fake" >&2; exit 2; }
bash "$R/scripts/sbtest.sh" up >/dev/null
eval "$(bash "$R/scripts/sbtest.sh" env)"
PROJ=$(mktemp -d); cd "$PROJ"
H=$SBTEST_HOME/.local/state/scranton-branch-herdr/sbtest/hive
L=$SBTEST_HOME/fakeclaude-jim.log
P() { herdr --session sbtest agent wait "$1" --timeout 15000 >/dev/null 2>&1; herdr --session sbtest agent prompt "$@" >/dev/null 2>&1; }
fail=0; check() { if eval "$2"; then echo "ok   $1"; else echo "FAIL $1"; fail=1; fi; }
# Like the plugin's [[events]] hook: a router pass, then the condition.
until_ok() { for _ in $(seq 1 "$1"); do $SB route >/dev/null 2>&1; eval "$2" && return 0; sleep 1; done; return 1; }
# The same without a router pass (something else must make it happen).
wait_for() { for _ in $(seq 1 "$1"); do eval "$2" && return 0; sleep 1; done; return 1; }

$SB orchestrator --cwd "$PROJ" >/dev/null
$SB hire jim --role "backend dev" >/dev/null

echo "== cost"
P jim 'hello'; P jim 'again'
check "ledger: two haiku prompts = \$0.0070" "wait_for 20 \"$SB cost --today | grep '^jim ' | grep -q '0.0070'\""
check "sb cost --office" "$SB cost --office | grep -q 'default .*\$0.0070'"
check "sidebar token \$sb_cost" "until_ok 10 \"herdr --session sbtest api snapshot 2>/dev/null | grep -q 'sb_cost'\""

echo "== breaker"
$SB limits set runaway_repeat 2 >/dev/null
for _ in 1 2 3 4; do P jim 'TOOL Bash {"command":"ls"}'; done
check "steer at 2 identical calls" "wait_for 20 \"grep 'HOOK PostToolUse' $L | grep -q 'office-breaker'\""
check "halt at 4: the turn stops" "wait_for 20 \"grep 'HOOK PostToolUse' $L | grep -q '\\\"continue\\\":false'\""
n=$(grep -c 'HOOK UserPromptSubmit' $L)
P jim 'TOOL Read {"file_path":"/etc/hosts"}'
check "halted: prompt blocked" "wait_for 20 \"[ \$(grep -c 'HOOK UserPromptSubmit' $L) -gt $n ]\" && grep 'HOOK UserPromptSubmit' $L | tail -1 | grep -q '\"decision\":\"block\"'"
check "halted: tool refused" "wait_for 10 \"grep 'HOOK PreToolUse' $L | tail -1 | grep -q 'Halted by the office breaker'\""
check "sb limits shows it" "$SB limits | grep '^jim ' | grep -q halted"
$SB send jim --from god --subject "while halted" "x" >/dev/null
for _ in 1 2 3; do sleep 1; $SB route >/dev/null 2>&1; done
check "no nudge while halted" "! grep -q 'PROMPT \[hive mail\].*while halted' $L"
$SB limits reset jim >/dev/null
check "reset: the mail that waited is delivered" "until_ok 20 \"grep -q 'PROMPT \[hive mail\].*while halted' $L\""
$SB limits set runaway_repeat 0 >/dev/null

echo "== usage limit"
$SB limits set limit_wait_secs 10 >/dev/null
herdr --session sbtest agent wait jim --timeout 20000 >/dev/null 2>&1
P jim 'LIMIT 16'
check "limited (transcript API error)" "wait_for 10 \"$SB limits | grep '^jim ' | grep -q limited\""
$SB send jim --from god --subject "after the limit" "y" >/dev/null
for _ in 1 2 3 4 5; do sleep 1; $SB route >/dev/null 2>&1; done
check "no nudge while limited" "! grep -q 'PROMPT \[hive mail\].*after the limit' $L"
check "the limit wake sleeper runs" "pgrep -f '$SB limits wake' >/dev/null"
# No router pass from here: the sleeper must lift the limit and deliver.
check "nudged by itself after the reset" "wait_for 60 \"grep -q 'PROMPT \[hive mail\].*after the limit' $L\""
check "log: limited, limit-lifted, halt, reset" "grep -q '\"kind\":\"limited\"' $H/log.jsonl && grep -q '\"kind\":\"limit-lifted\"' $H/log.jsonl && grep -q '\"kind\":\"breaker-halt\"' $H/log.jsonl && grep -q '\"kind\":\"breaker-reset\"' $H/log.jsonl"

pkill -f "$SB limits wake" 2>/dev/null
bash "$R/scripts/sbtest.sh" down >/dev/null
exit $fail
