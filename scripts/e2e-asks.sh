#!/usr/bin/env bash
# End to end: a worker's permission prompt, asked in the orchestrator's
# session. Isolated herdr and HOME, the fake claude (a line typed in its
# dialog is the human's answer).
set -u
R=$(cd "$(dirname "$0")/.." && pwd); cd "$R"
export SBTEST_HOME=$(mktemp -d /tmp/sbasks.XXXXXX) SBTEST_SESSION=sbasks$$
E=$SBTEST_HOME; mkdir -p "$E/bin" "$E/.config/herdr" "$E/proj"
ln -s "$(command -v herdr)" "$E/bin/herdr"
export PATH="$R/testdata/fakeclaude:$E/bin:/usr/local/bin:/usr/bin:/bin"
[ "$(command -v claude)" = "$R/testdata/fakeclaude/claude" ] || { echo "not the fake claude" >&2; exit 2; }
printf 'onboarding = false\n' >"$E/.config/herdr/config.toml"
fails=0
check() { if eval "$2"; then echo "ok   $1"; else echo "FAIL $1"; fails=$((fails + 1)); fi; }
wait_for() { for _ in $(seq 1 "${2:-80}"); do eval "$1" && return 0; sleep 0.25; done; return 1; }
SB() { (eval "$(bash scripts/sbtest.sh env)"; bin/sb "$@"); }
H() { bash scripts/sbtest.sh herdr "$@"; }
TM="tmux -L sbasks$$ -f /dev/null"
cleanup() {
  $TM kill-server 2>/dev/null; bash scripts/sbtest.sh down >/dev/null; sleep 1
  for q in $(pgrep -f "bin/sb "); do tr '\0' '\n' <"/proc/$q/environ" 2>/dev/null | grep -qx "HOME=$E" && kill "$q"; done
}
trap cleanup EXIT
bash scripts/sbtest.sh up >/dev/null; H plugin link "$PWD" >/dev/null 2>&1
SB orchestrator --cwd "$E/proj" >/dev/null 2>&1; SB hire jim --role dev >/dev/null 2>&1
HOME=$E $TM new-session -d -x 160 -y 45 "HOME=$E herdr --session $SBTEST_SESSION"; sleep 3
pane() { H agent list | python3 -c "import json,sys; print([a['pane_id'] for a in json.load(sys.stdin)['result']['agents'] if a.get('name')=='$1'][0])"; }
G=$(pane god); J=$(pane jim); gl=$E/fakeclaude-god.log; jl=$E/fakeclaude-jim.log
check "the default mode is auto" "head -1 $jl | grep -q '\"--permission-mode\", \"auto\"' && head -1 $gl | grep -q '\"--permission-mode\", \"auto\"'"
dialogs() { grep -c ^DIALOG "$gl"; }
decisions() { grep -c ^DECISION "$jl"; }
ASKS=$(find "$E/.local/state/scranton-branch-herdr" -type d -name agents | head -1 | xargs dirname)/control/asks

H pane run "$J" 'PERM Bash {"command": "npm test"}' >/dev/null
check "the question is in god's session, with the command" "wait_for '[ \$(dialogs) = 1 ]' && grep ^DIALOG $gl | tail -1 | grep -q 'command: npm test'"
check "the worker waits" "[ \$(decisions) = 0 ]"
n=$(grep -c ^PROMPT "$gl"); SB send god --from jim --act inform --subject hi "news" >/dev/null 2>&1; SB route; SB send god "and me" >/dev/null 2>&1; sleep 2
check "mail and chat do not type into the open question" "[ \$(decisions) = 0 ] && [ \$(dialogs) = 1 ]"
H pane run "$G" 'Allow once' >/dev/null
check "allowed: the worker goes on" "wait_for '[ \$(decisions) = 1 ]' && grep ^DECISION $jl | tail -1 | grep -q '\"behavior\":\"allow\"'"
check "once is once" "! grep ^DECISION $jl | tail -1 | grep -q updatedPermissions"
check "nothing is left waiting" "[ -z \"\$(ls $ASKS)\" ]"
idle() { wait_for "H agent list | python3 -c \"import json,sys; sys.exit(any(a['agent_status']=='working' for a in json.load(sys.stdin)['result']['agents']))\""; }

idle; H pane run "$J" 'PERM Bash {"command": "npm publish"}' >/dev/null
wait_for '[ $(dialogs) = 2 ]'; H pane run "$G" 'Deny / use a dry run' >/dev/null
check "denied, with the note" "wait_for '[ \$(decisions) = 2 ]' && grep ^DECISION $jl | tail -1 | grep -q 'deny.*use a dry run'"

idle; H pane run "$J" 'PERM Bash {"command": "npm ci"}' >/dev/null
wait_for '[ $(dialogs) = 3 ]'; H pane run "$G" 'ESC' >/dev/null; sleep 2
check "closing the question decides nothing" "[ \$(decisions) = 2 ]"
idle_god() { sleep 2; }
idle_god; H pane run "$G" 'ask me again about [permission]' >/dev/null
wait_for '[ $(dialogs) = 4 ]'; H pane run "$G" 'Always allow' >/dev/null
check "always: that rule, this session, no change of mode" "wait_for '[ \$(decisions) = 3 ]' && grep ^DECISION $jl | tail -1 | grep -q '\"destination\":\"session\"' && ! grep ^DECISION $jl | tail -1 | grep -q bypass"

idle; H pane run "$J" 'PERM AskUserQuestion {"questions": []}' >/dev/null
check "a question of the worker's goes to god by mail" "wait_for '[ \$(decisions) = 4 ]' && grep ^DECISION $jl | tail -1 | grep -q 'hive_send'"
idle; H pane run "$G" 'PERM Bash {"command": "ls"}' >/dev/null
check "god's own prompts stay in god's pane" "wait_for 'grep -q \"^DECISION .*{}\" $gl'"
idle; SB stop god >/dev/null 2>&1; H pane close "$G" >/dev/null 2>&1; sleep 2
H pane run "$J" 'PERM Bash {"command": "npm x"}' >/dev/null
check "without god, the worker's pane asks" "wait_for '[ \$(decisions) = 5 ]' && grep ^DECISION $jl | tail -1 | grep -q '{}'"
SB send god --from jim --act request --subject wake "are you there" >/dev/null 2>&1; SB route >/dev/null 2>&1
check "mail to an offline agent starts it" "wait_for \"H agent list | python3 -c \\\"import json,sys; sys.exit(not any(a.get('name')=='god' for a in json.load(sys.stdin)['result']['agents']))\\\"\" 160"

# God powers: god runs the floor through its MCP tools.
G=$(H agent get god | python3 -c "import json,sys; print(json.load(sys.stdin)['result']['agent']['pane_id'])" 2>/dev/null)
gl2=$E/fakeclaude-god.log
idle; H pane run "$G" 'MCP agent_stop {"name": "jim"}' >/dev/null
check "god stops a worker" "wait_for \"! H agent list | grep -q '\\\"jim\\\"'\" 80"
H pane run "$G" 'MCP agent_start {"name": "jim"}' >/dev/null
check "god starts it again" "wait_for \"H agent list | grep -q '\\\"jim\\\"'\" 160"
idle; H pane run "$G" 'MCP agent_edit {"name": "jim", "cwd": "/tmp"}' >/dev/null
check "folders need their own power" "wait_for 'grep -q \"power (folders)\" $gl2' 40"
SB office >/dev/null 2>&1; python3 - "$E" <<'P'
import json,sys,glob
for p in glob.glob(sys.argv[1]+'/.local/state/scranton-branch-herdr/*/hive/office.json'):
    o=json.load(open(p)); o['god_powers']={'start':False,'edit':True,'pause':True}; json.dump(o,open(p,'w'))
P
idle; H pane run "$G" 'MCP agent_stop {"name": "jim"}' >/dev/null
check "a power the human took back is refused" "wait_for 'grep -q \"power (start)\" $gl2' 40 && H agent list | grep -q '\"jim\"'"

# Variables reach an agent at its next start.
SB env set TEST_VAR=hello --agents jim >/dev/null 2>&1
J=$(H agent get jim | python3 -c "import json,sys; print(json.load(sys.stdin)['result']['agent']['pane_id'])" 2>/dev/null)
SB stop jim >/dev/null 2>&1; H pane close "$J" >/dev/null 2>&1; sleep 2; SB restart jim >/dev/null 2>&1
check "a variable reaches the agent at its next start" "wait_for 'grep -q \"^ENV TEST_VAR=hello\" $jl' 80"

# Two offices side by side: "two" opens next to default, which keeps running.
SB2() { (eval "$(bash scripts/sbtest.sh env)"; SB_OFFICE=two bin/sb "$@"); }
mkdir -p "$E/proj2"; SB office new two --project "$E/proj2" >/dev/null 2>&1
check "a second office runs next to the first, its agents two_<name> in herdr" "wait_for 'H agent get two_god >/dev/null 2>&1' 160 && H agent get god >/dev/null 2>&1 && H agent get jim >/dev/null 2>&1"
check "both offices are listed as running" "[ \$(SB office list | grep -c '●') = 2 ]"
out=$(SB2 send god "hello two" 2>&1)
check "the second office calls its god god" "echo \"\$out\" | grep -q '^to god' && ! echo \"\$out\" | grep -q offline && wait_for 'grep -q \"PROMPT hello two\" $gl' 80"
SB office close two >/dev/null 2>&1
check "closing it leaves the first one running" "wait_for '! H agent get two_god >/dev/null 2>&1' 40 && H agent get god >/dev/null 2>&1 && [ \$(SB office list | grep -c '●') = 1 ]"
exit $((fails > 0))
