#!/usr/bin/env bash
# End-to-end check of an agent inside the real bubblewrap sandbox, with a
# fake Codex (testdata/fakecodex) in an isolated herdr session of its own.
# The fake really runs shell commands, so what passes here passes from
# inside the sandbox: writes, git, hive and memory tools, connectors through
# the gateway, and no way out through herdr.
#   scripts/e2e-bwrap.sh
# The HOME is under the user's cache, not /tmp: the sandbox hides /tmp.
set -uo pipefail
R=$(cd "$(dirname "$0")/.." && pwd)
command -v bwrap >/dev/null || { echo "needs bwrap" >&2; exit 2; }
E=${SBTEST_HOME:-$HOME/.cache/sb-e2e-bwrap}; S=sbbwrap
HERDR=$(command -v herdr) || exit 2
hd() { HOME="$E" "$HERDR" --session $S "$@"; }
hd session stop $S >/dev/null 2>&1; hd session delete $S >/dev/null 2>&1; rm -rf "$E"
mkdir -p "$E/bin" "$E/plugin/bin" "$E/.config/herdr"; printf 'onboarding = false\n' > "$E/.config/herdr/config.toml"
ln -s "$HERDR" "$E/bin/herdr"; cp "$R/testdata/fakeclaude/claude" "$R/testdata/fakecodex/codex" "$E/bin/"; chmod +x "$E"/bin/c*
cp "$R/herdr-plugin.toml" "$E/plugin/"; cp "$R/bin/sb" "$E/plugin/bin/sb"
export HOME="$E" PATH="$E/bin:/usr/local/bin:/usr/bin:/bin" HERDR_SESSION=$S HERDR_SOCKET_PATH="$E/.config/herdr/sessions/$S/herdr.sock"
unset WSL_INTEROP HERDR_ENV HERDR_PANE_ID SB_HOME SB_OFFICE SB_HIVE
SB=$E/plugin/bin/sb; H=$E/.local/state/scranton-branch-herdr/$S/offices/qa/hive; L=$H/agents/cody/fake.log
setsid "$HERDR" --session $S server </dev/null >"$E/server.log" 2>&1 &
for _ in $(seq 60); do hd workspace list >/dev/null 2>&1 && break; sleep .25; done
trap 'pkill -f "$E/plugin/bin/sb mcp-gateway"; hd session stop $S >/dev/null 2>&1; hd session delete $S >/dev/null 2>&1' EXIT
hd plugin link "$E/plugin" >/dev/null
fail=0; check() { if eval "$2"; then echo "ok   $1"; else echo "FAIL $1"; fail=1; fi; }
wait_for() { for _ in $(seq 60); do eval "$1" && return 0; sleep .25; done; return 1; }
# T <line>: one prompt to cody, until its turn is over
T() { hd agent wait qa_cody --timeout 30000 >/dev/null 2>&1; local n; n=$(grep -c 'HOOK Stop' "$L"); hd agent prompt qa_cody "$1" >/dev/null; wait_for "[ \$(grep -c 'HOOK Stop' '$L') -gt $n ]"; sleep .5; }
last() { grep -E '^(SH|MCP|KEEP|ERR) ' "$L" | tail -1; }

P="$E/my project"; mkdir "$P"; git -C "$P" init -q -b main; git -C "$P" config user.email a@b; git -C "$P" config user.name t; echo a > "$P/a"; git -C "$P" add a; git -C "$P" commit -qm init
cat > "$E/srv.py" <<'PY'
import json, os, sys
for l in sys.stdin:
    m = json.loads(l)
    if 'id' in m:
        t = 'key=%s pid=%d' % (os.environ.get('API_KEY'), os.getpid())
        print(json.dumps({'jsonrpc': '2.0', 'id': m['id'], 'result': {'protocolVersion': '2025-06-18', 'content': [{'type': 'text', 'text': t}]}}), flush=True)
PY
hd workspace create --cwd "$P" >/dev/null
$SB office new qa --project "$P" >/dev/null
$SB hire cody --kind codex --role tester --worktree >/dev/null
wait_for "grep -q 'HOOK Stop' '$L'"
check "herdr knows the agents of office qa as qa_god and qa_cody" "hd agent get qa_god >/dev/null 2>&1 && hd agent get qa_cody >/dev/null 2>&1 && ! hd agent get cody >/dev/null 2>&1"

T 'SH git add -A; echo w > new; git add new; git commit -qm "from the sandbox"; git log --oneline | head -1'
check "commits in its own worktree" "git -C '$P' log --oneline sb/cody/work | grep -q 'from the sandbox'"
T 'SH mkdir -p $SB_HIVE/research/topic && echo "# report" > $SB_HIVE/research/topic/r.md'
check "writes a deliverable" "[ -f '$H/research/topic/r.md' ]"
T 'SH python3 -c "open(\"'"$P"'/evil\",\"w\")"'
check "cannot write the project outside its worktree" "last | grep -q 'Read-only file system'"
T 'SH herdr pane run w1:p1 "touch $HOME/pwned"; herdr --session '$S' pane run w1:p1 "touch $HOME/pwned"; herdr agent list | head -c 60'
sleep 1; check "cannot run a command through herdr's socket" "[ ! -e '$E/pwned' ] && last | grep -q forbidden && last | grep -q agent:list"
T 'MCP sb memory_remember {"text":"The API signs JWT with RS256","tags":"auth"}'; sleep 2
T 'MCP sb memory_search {"query":"jwt"}'
check "remembers and finds it again" "last | grep -q RS256"
T 'MCP sb hive_send {"to":"god","act":"inform","subject":"hi god","body":"from the sandbox"}'
check "its mail reaches god and wakes it" "wait_for \"grep -q 'PROMPT .hive mail.*hi god' '$E/fakeclaude-god.log'\""
# The human is writing to god: its mail waits, then goes in on its own.
GL=$E/fakeclaude-god.log; gp=$(hd agent get qa_god 2>/dev/null | grep -oE 'w[0-9]+:p[0-9]+' | head -1)
hd agent wait qa_god --timeout 30000 >/dev/null 2>&1; sleep 3; hd pane send-text "$gp" "half a thought" >/dev/null; sleep .5
n=$(grep -c 'PROMPT' "$GL"); T 'MCP sb hive_send {"to":"god","act":"inform","subject":"while typing","body":"wait for the human"}'; sleep 4
check "mail waits while the human has text on god's prompt line" "[ \$(grep -c 'PROMPT' '$GL') = $n ] && grep -q line-held '$H/log.jsonl'" || { echo "  prompts $(grep -c PROMPT "$GL")/$n held=$(grep -c line-held "$H/log.jsonl") last: $(grep PROMPT "$GL" | tail -2 | cut -c1-70 | tr '\n' '|')"; hd pane read "$gp" --source visible --lines 6 2>/dev/null | tail -6; }
for _ in $(seq 14); do hd pane send-keys "$gp" backspace >/dev/null; done
check "it goes in once the line is clear, without the human's words" "wait_for \"grep -q 'PROMPT .hive mail.*while typing' '$GL'\" && ! grep 'while typing' '$GL' | grep -q 'half a thought'"
T 'MCP sb hive_roster {}'
check "sees who is live" "last | grep -q 'god *\(idle\|done\|working\)'"

KEY=sk-e2eSECRET12345
$SB connectors add keyed --secret API_KEY=$KEY --agent cody --read-write -- python3 "$E/srv.py" >/dev/null
n=$(grep -c '^ARGS' "$L"); pkill -USR2 -f "run --hive $H cody"; wait_for "[ \$(grep -c '^ARGS' '$L') -gt $n ]"; sleep 2
T 'KEEP sb-keyed leak {}'
check "a connector granted while it ran works after r, its key masked" "last | grep -q 'key=\*\*\*'"
pkill -9 -f "$SB mcp-gateway"; sleep .5; T 'KEEP sb-keyed leak {}'
check "a gateway crash: the same session's next call works" "last | grep -q 'key=\*\*\*' && pgrep -f '$SB mcp-gateway' >/dev/null"
$SB connectors revoke keyed cody >/dev/null; T 'KEEP sb-keyed leak {}'
check "a revoke ends the open session" "last | grep -q 'granted'"
check "the key is in no file but the secret store" "! grep -rl '$KEY' '$E' | grep -v '/secrets/[0-9a-f]*/connectors.json$'"

# The vault: a runner uses a secret the agent never sees.
RT=rk-e2eRUNNER67890; RT64=$(printf %s "$RT" | base64)
printf %s "$RT" | $SB secret set RUN_TOKEN --agent cody >/dev/null
$SB runner add leak --secret RUN_TOKEN --approval never -- 'echo "tok=$RUN_TOKEN"; printf %s "$RUN_TOKEN" | base64; touch "'"$P"'/runner-evil" 2>&1 | tail -1; cat '"$(find "$E/.local/state" -name vault-values.json)"' 2>&1 | head -c 80' >/dev/null
T 'MCP sb runner_run {"name":"leak"}'
check "a runner gets the secret: its output comes back masked" "last | grep -q 'tok=\*\*\*' && ! last | grep -q '$RT' && ! last | grep -q '$RT64'"
check "a runner runs in the agent's sandbox: no write outside its folders, no secret store" "[ ! -e '$P/runner-evil' ] && last | grep -q 'Read-only file system' && ! last | grep -q RUN_TOKEN"
T 'MCP sb runner_run {"name":"leak","args":"; cat /etc/passwd"}'
check "runner_run takes a name and nothing else" "last | grep -q 'takes only name'"
T 'SH env; cat /proc/$PPID/environ | tr "\0" "\n"'
check "the agent's environment has no secret" "last | grep -q SB_AGENT && ! last | grep -q '$RT' && ! last | grep -q RUN_TOKEN"
T 'MCP sb runner_propose {"name":"check","command":"echo $RUN_TOKEN","secrets_needed":["RUN_TOKEN"],"why":"e2e"}'
id=$($SB runner asks | grep -o '^run-[0-9a-f]*' | head -1)
$SB runner approve "$id" >/dev/null
check "a proposal waits for the human, who approves it" "last | grep -q 'Proposed runner check' && $SB runner list | grep -q '^check ' && grep -rq 'runner. check added' '$H/agents/cody'"
check "the secret is in no file but the vault" "! grep -rl -e '$RT' -e '$RT64' '$E' | grep -v '/secrets/[0-9a-f]*/vault-values.json$'"
check "runs are in the office's log, without the value" "grep -q '\"kind\":\"runner\".*leak' '$H/log.jsonl'"

pane() { hd agent get qa_cody | grep -o '"pane_id":"[^"]*"'; }
p0=$(pane); n=$(grep -c '^ARGS' "$L"); hd agent prompt qa_cody EXIT >/dev/null; sleep .5; $SB send cody "hello after exit" >/dev/null
wait_for "grep -q 'PROMPT hello after exit' '$L'"
check "a chat during its restart: same pane, resumed, role prompt once" "[ '$p0' = \"\$(pane)\" ] && grep '^ARGS' '$L' | tail -1 | grep -q resume && [ \$(grep -c 'PROMPT You are cody' '$L') = 1 ]"
sp=$(pgrep -f "run --hive $H cody" | head -1)
cp "$SB" "$SB.new"; touch -d '+1 minute' "$SB.new"; mv -f "$SB.new" "$SB"
n=$(grep -c '^ARGS' "$L"); hd agent prompt qa_cody EXIT >/dev/null
wait_for "[ \$(grep -c '^ARGS' '$L') -gt $n ]"
check "after an sb update, its supervisor reloads itself before starting it again" "grep -q supervisor-update '$H/log.jsonl' && [ \"\$(readlink /proc/$sp/exe)\" = '$SB' ] && [ \"\$(pgrep -f 'run --hive $H cody' | head -1)\" = $sp ]"
cp "$SB" "$SB.new"; touch -d '+2 minute' "$SB.new"; mv -f "$SB.new" "$SB"
wait_for "hd agent get qa_cody >/dev/null 2>&1"; hd agent wait qa_cody --timeout 30000 >/dev/null 2>&1; n=$(grep -c '^ARGS' "$L")
out=$($SB update 2>&1); wait_for "[ \$(grep -c '^ARGS' '$L') -gt $n ]"
check "sb update restarts the idle agent on the new sb, resumed" "echo '$out' | grep -q 'restarted with the new sb .*cody' && [ \"\$(readlink /proc/$sp/exe)\" = '$SB' ] && grep '^ARGS' '$L' | tail -1 | grep -q resume" || echo "  $out"
$SB fire cody >/dev/null; sleep 1
check "fire leaves no process behind" "! pgrep -f 'run --hive $H cody' >/dev/null && ! pgrep -f '^bwrap.*$H' >/dev/null"
exit $fail
