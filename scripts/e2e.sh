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
$SB send jim --from god --subject "build the API" "please build the API" >/dev/null; sleep 4
check "idle agent woken by agent.prompt" "grep -q 'PROMPT \[hive mail\]' $L"
P jim 'TOOL Read {"file_path":"/etc/hosts"}' ; sleep 0.7
herdr --session sbtest agent get jim | grep -q working
$SB send jim --from god --subject "also add tests" "and tests" >/dev/null; sleep 5
check "busy agent: mail steered by its hook" "grep 'HOOK PostToolUse' $L | tail -1 | grep -q 'also add tests'"
printf '{"to":"god","act":"inform","subject":"API done","body":"done"}' > "$H/agents/jim/outbox/m1.json"
P jim 'hello'; sleep 6
check "outbox routed at Stop, god woken" "grep -q 'PROMPT \[hive mail\].*API done' $SBTEST_HOME/fakeclaude-god.log"
G=$SBTEST_HOME/fakeclaude-god.log
P god 'MCP hire_request {"name":"pam","role":"tester"}'; sleep 3
herdr --session sbtest agent wait god --timeout 90000 >/dev/null 2>&1
check "orchestrator hires through MCP: one pane, one agent" "[ \$(herdr --session sbtest agent list | grep -o '\"name\":\"pam\"' | wc -l) -eq 1 ]"
check "hire answered in god's inbox" "ls $H/agents/god/inbox | xargs -I{} cat $H/agents/god/inbox/{} | grep -q '\[hired\] pam'"
P god 'MCP hive_send {"to":"pam","act":"request","subject":"write tests","body":"for the API"}'; sleep 6
check "MCP send delivered and woke pam" "grep -q 'PROMPT \[hive mail\].*write tests' $SBTEST_HOME/fakeclaude-pam.log"
P pam 'MCP memory_remember {"text":"The API signs JWT with RS256","tags":"auth"}'; sleep 4
P god 'MCP memory_search {"query":"jwt"}'; sleep 4
check "shared memory: pam remembers, god finds it" "grep 'MCP memory_search' $G | grep -q RS256"
P god 'MCP hive_roster {}'; sleep 4
check "roster shows herdr state" "grep 'MCP hive_roster' $G | grep -q 'pam'"
P jim 'MCP hire_request {"name":"rogue","role":"x"}'; sleep 4
check "hire_request is not offered to workers" "grep 'MCP hire_request' $L | grep -q 'unknown tool'"

echo "== supervised panes"
sup() { pgrep -fc "sb run --hive $H $1\$"; }
GP=$(herdr --session sbtest agent get god | grep -o '"pane_id":"[^"]*"' | cut -d'"' -f4)
n0=$(grep -c '^ARGS' $G)
P god EXIT; sleep 0.5
$SB send god "hello after exit" >/dev/null
sleep 3
check "chat during a supervisor restart: same pane, one supervisor, typed in" \
  "[ \"\$(sup god)\" = 1 ] && herdr --session sbtest agent get god | grep -q '\"pane_id\":\"$GP\"' && grep -q 'PROMPT hello after exit' $G"
check "restart reuses the session id" "[ \$(grep '^ARGS' $G | grep -o 'session-id\", \"[0-9a-f-]*' | sort -u | wc -l) -eq 1 ] && [ \$(grep -c '^ARGS' $G) -gt $n0 ]"
P god EXIT
for _ in $(seq 1 60); do herdr --session sbtest pane read "$GP" --source visible --lines 3 2>/dev/null | grep -q 'really quit' && break; sleep 0.1; done
herdr --session sbtest pane send-keys "$GP" q >/dev/null; sleep 2
check "q quits: no supervisor, god offline" "[ \"\$(sup god)\" = 0 ] && ! herdr --session sbtest agent get god >/dev/null 2>&1"
$SB send god "revive please" >/dev/null; sleep 2
check "chat to offline god revives it, one supervisor" "[ \"\$(sup god)\" = 1 ] && grep -q 'PROMPT revive please' $G"
exit $fail
