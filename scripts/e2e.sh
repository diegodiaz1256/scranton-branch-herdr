#!/usr/bin/env bash
# End-to-end check against the isolated sbtest herdr server (scripts/sbtest.sh).
# A fake `claude` (testdata/fakeclaude) that herdr recognises as Claude Code
# runs the hooks from --settings like the real CLI and logs to
# $HOME/fakeclaude-<agent>.log, so no API key or real agent is needed.
#   scripts/e2e.sh [--unsafe-no-sandbox]
set -uo pipefail
R=$(cd "$(dirname "$0")/.." && pwd)
SB=$R/bin/sb
UNSAFE=${1:-}
bash "$R/scripts/sbtest.sh" down >/dev/null
SBTEST_HOME=${SBTEST_HOME:-/tmp/sbhome}
rm -rf "$SBTEST_HOME/.local/state/scranton-branch-herdr" "$SBTEST_HOME"/fakeclaude-*.log
export PATH="$R/testdata/fakeclaude:$PATH"
bash "$R/scripts/sbtest.sh" up >/dev/null
eval "$(bash "$R/scripts/sbtest.sh" env)"
PROJ=$(mktemp -d); cd "$PROJ"
H=$SBTEST_HOME/.local/state/scranton-branch-herdr/sbtest/hive
P() { herdr --session sbtest agent wait "$1" --timeout 15000 >/dev/null 2>&1; herdr --session sbtest agent prompt "$@" >/dev/null 2>&1; }
fail=0; check() { if eval "$2"; then echo "ok   $1"; else echo "FAIL $1"; fail=1; fi; }

echo "== sandbox: $($SB sandbox | head -1)"
if [ -z "$UNSAFE" ] && ! command -v bwrap >/dev/null && [ "$(uname)" = Linux ]; then
  $SB hire jim >/dev/null 2>&1; check "no bwrap: hire fails closed" "[ $? -ne 0 ]"
  UNSAFE=--unsafe-no-sandbox
fi
$SB orchestrator $UNSAFE --cwd "$PROJ" >/dev/null
$SB hire jim --role "backend dev" $UNSAFE >/dev/null
check "hire again adopts, no second agent" "$SB hire jim $UNSAFE | grep -q adopted"
L=$SBTEST_HOME/fakeclaude-jim.log
P jim 'TOOL Write {"file_path":"/etc/evil"}'
P jim "TOOL Write {\"file_path\":\"$PROJ/ok.txt\"}"
P jim "TOOL Write {\"file_path\":\"$H/agents/god/inbox/x.json\"}"
P jim "TOOL Edit {\"file_path\":\"$H/agents/jim/settings.json\"}"
P jim 'TOOL Bash {"command":"ls"}'; sleep 4
check "write outside folders refused" "grep -q 'Refused: /etc/evil is outside your folders' $L"
check "write inside allowed" "grep 'HOOK PreToolUse' $L | sed -n 2p | grep -q '{}'"
check "write into another agent's folder refused" "grep -q \"inside another agent's folder\" $L"
check "control file refused" "grep -q 'control files' $L"
if [ "$UNSAFE" = --unsafe-no-sandbox ]; then check "unsandboxed shell refused" "grep -q 'no OS sandbox' $L"; fi
$SB send jim --subject "build the API" "please build the API" >/dev/null; sleep 4
check "idle agent woken by agent.prompt" "grep -q 'PROMPT You have new hive inbox' $L"
P jim 'TOOL Read {"file_path":"/etc/hosts"}' ; sleep 0.7
herdr --session sbtest agent get jim | grep -q working
$SB send jim --subject "also add tests" "and tests" >/dev/null; sleep 5
check "busy agent: mail steered by its hook" "grep 'HOOK PostToolUse' $L | tail -1 | grep -q 'also add tests'"
printf '{"to":"god","act":"inform","subject":"API done","body":"done"}' > "$H/agents/jim/outbox/m1.json"
P jim 'hello'; sleep 6
check "outbox routed at Stop, god woken" "grep -q 'PROMPT You have new hive inbox.*API done' $SBTEST_HOME/fakeclaude-god.log"
exit $fail
