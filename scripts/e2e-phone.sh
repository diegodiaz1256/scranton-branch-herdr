#!/usr/bin/env bash
# End to end: an office in herdr-core, as herdr's phone app sees it. Its own
# herdr session, HOME and core, the fake claude, and a 46x30 terminal as the
# phone. Needs herdr-core (SB_HERDR_CORE=/path, or on PATH) and tmux.
set -u
R=$(cd "$(dirname "$0")/.." && pwd); cd "$R"
CORE=${SB_HERDR_CORE:-$(command -v herdr-core || true)}
[ -x "$CORE" ] || { echo "SKIP: no herdr-core"; exit 0; }
export SBTEST_HOME=$(mktemp -d /tmp/sbphone.XXXXXX) SBTEST_SESSION=sbphone$$
E=$SBTEST_HOME; mkdir -p "$E/bin" "$E/.config/herdr" "$E/proj"
ln -s "$(command -v herdr)" "$E/bin/herdr"; ln -s "$CORE" "$E/bin/herdr-core"
export PATH="$R/testdata/fakeclaude:$E/bin:/usr/local/bin:/usr/bin:/bin"
[ "$(command -v claude)" = "$R/testdata/fakeclaude/claude" ] || { echo "not the fake claude" >&2; exit 2; }
printf 'onboarding = false\n' >"$E/.config/herdr/config.toml"
unset SB_HERDR_CORE HC_SESSION HC_SOCKET HC_TERMINAL_ID HC_TERMINAL_SOCKET HC_SCOPE XDG_STATE_HOME XDG_CONFIG_HOME
fails=0
check() { if eval "$2"; then echo "ok   $1"; else echo "FAIL $1"; fails=$((fails + 1)); fi; }
wait_for() { for _ in $(seq 1 "${2:-60}"); do eval "$1" && return 0; sleep 0.25; done; return 1; }
SB() { (eval "$(bash scripts/sbtest.sh env)"; bin/sb "$@"); }
H() { bash scripts/sbtest.sh herdr "$@"; }
# As an SSH login: no XDG_RUNTIME_DIR.
HC() { env -u XDG_RUNTIME_DIR HOME="$E" herdr-core "$@"; }
field() { HC get "$1" --json 2>/dev/null | python3 -c "import json,sys
d=json.load(sys.stdin)
for k in '$2'.split('.'): d=(d or {}).get(k)
print(d)"; }
TM="tmux -L sbphone$$ -f /dev/null"
phone() { $TM new-session -d -s "$1" -x 46 -y 30 "env -u XDG_RUNTIME_DIR HOME=$E herdr-core attach $1"; }
shows() { $TM capture-pane -t "$1" -p | grep -q -- "$2"; }
cleanup() {
  $TM kill-server 2>/dev/null; HC server stop >/dev/null 2>&1
  bash scripts/sbtest.sh down >/dev/null; sleep 1
  for q in $(pgrep -f "sb |herdr-core" ); do tr '\0' '\n' <"/proc/$q/environ" 2>/dev/null | grep -qx "HOME=$E" && kill "$q"; done
}
trap cleanup EXIT
bash scripts/sbtest.sh up >/dev/null; H plugin link "$PWD" >/dev/null 2>&1
SB orchestrator --cwd "$E/proj" >/dev/null 2>&1; SB hire jim --role dev >/dev/null 2>&1
live() { H agent list | grep -q "\"name\":\"$1\""; }
wait_for "live jim"

check "off until asked" "! HC ls 2>/dev/null | grep -q god"
SB phone on
check "the office and its agents are in the app, the office first" "wait_for \"[ \\\$(HC ls --json | grep -o '\\\"name\\\":\\\"[a-z]*' | cut -d: -f2 | tr -d '\\\"' | tr '\\n' ' ' | grep -c 'office god jim') = 1 ]\""
check "each says its state" "wait_for '[ \"\$(field god status.state)\" = idle ] && [ \"\$(field office status.state)\" = idle ]'"
check "with its engine and role" "[ \"\$(field jim status.app)\" = claude ] && field jim status.title | grep -q dev"
SB phone on >/dev/null; sleep 1
check "asking twice opens no second one" "[ \$(HC ls --json | grep -o '\"name\"' | wc -l) = 3 ]"

JP=$(H agent list | python3 -c "import json,sys; print([a['pane_id'] for a in json.load(sys.stdin)['result']['agents'] if a.get('name')=='jim'][0])")
width() { H pane read "$JP" --source visible | awk '{ if (length($0)>m) m=length($0) } END { print m+0 }'; }
tty_of() { local p; p=$(pgrep -f "sb run .*jim$" | while read -r q; do tr '\0' '\n' <"/proc/$q/environ" 2>/dev/null | grep -qx "HOME=$E" && echo "$q"; done | head -1); readlink "/proc/$p/fd/0"; }
cols() { stty size <"$(tty_of)" | cut -d' ' -f2; }
before=$(cols)
phone jim
check "opening it shows the agent's screen" "wait_for \"shows jim 'Welcome to Claude'\""
check "at the phone's width" "wait_for '[ \"\$(cols)\" = 46 ]'"
$TM send-keys -t jim -l "hello from the phone"; sleep 0.3; $TM send-keys -t jim Enter
check "what is written there reaches the agent" "wait_for \"grep -q 'hello from the phone' $E/fakeclaude-jim.log\""
$TM kill-session -t jim
check "a desk that is open gets its size back" "HOME=$E $TM new-session -d -s pc -x 160 -y 45 \"HOME=$E herdr --session $SBTEST_SESSION\"; H agent focus jim >/dev/null 2>&1; wait_for '[ \"\$(cols)\" -gt 100 ]'"
phone jim
check "the phone takes it again" "wait_for '[ \"\$(cols)\" = 46 ]'"
$TM kill-session -t jim
check "also when the phone leaves with the desk open" "wait_for '[ \"\$(cols)\" -gt 100 ]'"
check "closing it in the app ends the view, not the agent" "HC kill jim >/dev/null; sleep 2; live jim"
SB phone on >/dev/null
check "and it can come back" "wait_for '[ \"\$(field jim state)\" = live ]'"

# Something for the human: the office's entry asks, and takes the answer.
HIVE=$(SB phone status >/dev/null; find "$E/.local/state/scranton-branch-herdr" -type d -name agents | head -1 | xargs dirname)
SB send human --from god --act query --subject "Which color?" "Red or blue?" >/dev/null 2>&1
check "mail for the human: the office needs you" "wait_for '[ \"\$(field office status.state)\" = blocked ]' && field office status.msg | grep -q 'Which color'"
phone office
check "the list shows it" "wait_for \"shows office 'Waits for you'\" && shows office 'god'"
$TM send-keys -t office -l "1"; $TM send-keys -t office Enter
check "its number opens it" "wait_for \"shows office 'Red or blue'\""
$TM send-keys -t office -l "Blue, please"; $TM send-keys -t office Enter
check "the answer goes out and nothing waits" "wait_for \"shows office 'sent to god'\" && wait_for '[ \"\$(field office status.state)\" = idle ]'"
check "god has it" "wait_for \"grep -rqs 'Blue, please' '$HIVE/agents/god'\""

SB send god "please do it" >/dev/null
check "the orchestrator works, then is done until seen" "wait_for '[ \"\$(field god status.state)\" = working ]' && wait_for '[ \"\$(field god status.state)\" = done ]'"
phone god
check "looking at it is enough" "wait_for '[ \"\$(field god status.state)\" = idle ]'"
$TM kill-session -t god; sleep 3
check "and it stays seen" "[ \"\$(field god status.state)\" = idle ]"

SB stop jim >/dev/null 2>&1 || SB fire jim >/dev/null 2>&1
SB phone off >/dev/null
check "off: every entry goes, the orchestrator stays" "wait_for '! HC ls --json | grep -q \"\\\"name\\\"\"' 80 && live god"
exit $((fails > 0))
