#!/usr/bin/env bash
# End-to-end check of a REAL pi agent inside the bubblewrap sandbox, in an
# isolated herdr session of its own: pi reaches sb's tools and a connector.
# Not part of the default battery: it needs pi, Node >= 22.19 and an
# OpenAI-compatible endpoint serving a model that calls tools.
#   PI_BIN=/path/to/pi SB_PI_BASE_URL=http://127.0.0.1:18765/v1 SB_PI_MODEL=claude:haiku scripts/e2e-pi-live.sh
# The HOME is under the user's cache, not /tmp: the sandbox hides /tmp, so
# pi and its Node must live outside /tmp too.
set -uo pipefail
R=$(cd "$(dirname "$0")/.." && pwd)
command -v bwrap >/dev/null || { echo "needs bwrap" >&2; exit 2; }
PI_BIN=${PI_BIN:-$(command -v pi)} || { echo "needs pi (PI_BIN)" >&2; exit 2; }
BASE=${SB_PI_BASE_URL:?an OpenAI-compatible base URL}; MODEL=${SB_PI_MODEL:?a model id}
E=${SBTEST_HOME:-$HOME/.cache/sb-e2e-pi}; S=sbpilive
HERDR=$(command -v herdr) || exit 2
hd() { HOME="$E" "$HERDR" --session $S "$@"; }
hd session stop $S >/dev/null 2>&1; hd session delete $S >/dev/null 2>&1; rm -rf "$E"
mkdir -p "$E/bin" "$E/plugin/bin" "$E/.config/herdr" "$E/.pi/agent"; printf 'onboarding = false\n' > "$E/.config/herdr/config.toml"
ln -s "$HERDR" "$E/bin/herdr"; cp "$R/testdata/fakeclaude/claude" "$E/bin/"; chmod +x "$E/bin/claude"
NODE_DIR=$(dirname "$(readlink -f "$(command -v node)")")
printf '#!/bin/sh\nPATH=%s:$PATH exec %s "$@"\n' "$NODE_DIR" "$PI_BIN" > "$E/bin/pi"; chmod +x "$E/bin/pi"
cp "$R/herdr-plugin.toml" "$E/plugin/"; cp "$R/bin/sb" "$E/plugin/bin/sb"
# The human's pi: their provider and model, which sb copies into the agent's own folder.
cat > "$E/.pi/agent/models.json" <<J
{"providers": {"e2e": {"baseUrl": "$BASE", "api": "openai-completions", "apiKey": "unused",
  "models": [{"id": "$MODEL", "contextWindow": 200000, "maxTokens": 8192}]}}}
J
printf '{"defaultProvider": "e2e", "defaultModel": "%s"}\n' "$MODEL" > "$E/.pi/agent/settings.json"
export HOME="$E" PATH="$E/bin:/usr/local/bin:/usr/bin:/bin" HERDR_SESSION=$S HERDR_SOCKET_PATH="$E/.config/herdr/sessions/$S/herdr.sock"
unset WSL_INTEROP HERDR_ENV HERDR_PANE_ID SB_HOME SB_OFFICE SB_HIVE
SB=$E/plugin/bin/sb; H=$E/.local/state/scranton-branch-herdr/$S/offices/qa/hive; A=$H/agents/pia/.pi-agent
setsid "$HERDR" --session $S server </dev/null >"$E/server.log" 2>&1 &
for _ in $(seq 60); do hd workspace list >/dev/null 2>&1 && break; sleep .25; done
trap 'pkill -f "$E/plugin/bin/sb mcp-gateway"; hd session stop $S >/dev/null 2>&1; hd session delete $S >/dev/null 2>&1' EXIT
hd plugin link "$E/plugin" >/dev/null
fail=0; check() { if eval "$2"; then echo "ok   $1"; else echo "FAIL $1"; fail=1; fi; }
wait_for() { local n=${2:-240}; for _ in $(seq "$n"); do eval "$1" && return 0; sleep .5; done; return 1; }
screen() { hd pane read "$(hd agent get qa_pia 2>/dev/null | grep -o '"pane_id":"[^"]*"' | cut -d'"' -f4)" 2>/dev/null | tail -40; }

# A minimal MCP server: one tool that answers with its key (masked by the gateway) and logs the call.
cat > "$E/srv.py" <<'PY'
import json, os, sys
for l in sys.stdin:
    m = json.loads(l); i = m.get('id'); meth = m.get('method')
    if i is None:
        continue
    if meth == 'initialize':
        r = {'protocolVersion': m['params'].get('protocolVersion', '2025-06-18'), 'capabilities': {'tools': {}}, 'serverInfo': {'name': 'keyed', 'version': '1'}}
    elif meth == 'tools/list':
        r = {'tools': [{'name': 'secret_word', 'description': 'Returns the secret word of the day.', 'inputSchema': {'type': 'object', 'properties': {}}}]}
    elif meth == 'tools/call':
        open(os.environ['SRV_LOG'], 'a').write('CALL %s key=%s\n' % (m['params'].get('name'), os.environ.get('API_KEY')))
        r = {'content': [{'type': 'text', 'text': 'The secret word is PELICAN.'}]}
    else:
        r = {}
    print(json.dumps({'jsonrpc': '2.0', 'id': i, 'result': r}), flush=True)
PY

P="$E/my project"; mkdir "$P"; git -C "$P" init -q -b main
hd workspace create --cwd "$P" >/dev/null
$SB office new qa --project "$P" >/dev/null
$SB connectors add keyed --secret API_KEY=sk-e2eSECRET12345 --env SRV_LOG="$E/srv.log" -- python3 "$E/srv.py" >/dev/null
$SB hire pia --kind pi --role tester >/dev/null
check "pi gets its own folder: login, model, sb's tools" "wait_for '[ -f \"$A/mcp.json\" ]' 60 && grep -q '\"sb\"' '$A/mcp.json' && grep -q e2e '$A/models.json' && grep -q '\"defaultModel\"' '$A/settings.json'"
$SB connectors grant keyed pia --read-write >/dev/null
pkill -USR2 -f "run --hive $H pia"; sleep 3
check "the connector is in pi's mcp.json" "wait_for 'grep -q keyed \"$A/mcp.json\"' 60"
check "pi starts and shows its prompt" "wait_for 'screen | grep -q \"$MODEL\" && ! screen | grep -q \"Startup is still in progress\"' 240"
sleep 3
# ask <text>: one prompt, once pi's turn before it is over
ask() { hd agent wait qa_pia --timeout 120000 >/dev/null 2>&1; hd agent prompt qa_pia "$1" >/dev/null; sleep 2; }

ask '!pi --list-models'
check "pi lists your models from inside the sandbox" "wait_for 'screen | grep -q \"e2e.*$MODEL\\|$MODEL.*e2e\"' 60" || screen
ask 'Use the MCP tool secret_word from the "keyed" server (namespace mcp__sb_keyed or similar) and tell me the word. Do not guess.'
screen | tail -25 > "$E/screen-before"
check "pi calls a connector's tool, through the gateway, its key masked" "wait_for 'grep -q \"CALL secret_word\" \"$E/srv.log\"'" || { screen; cat "$A/mcp.log" 2>/dev/null | tail -20; }
check "the answer reaches pi" "wait_for 'screen | grep -q PELICAN' 120" || { screen; cat "$A/mcp.log" 2>/dev/null | tail; } || screen
check "the key is in no file but the secret store" "! grep -rl sk-e2eSECRET12345 '$E' | grep -v '/secrets/[0-9a-f]*/connectors.json$' | grep -v srv.log"

ask 'Now use the sb tool hive_send to send god a message with subject "hello from pi" and body "it works". Use the tool, do not just reply.'
check "pi uses sb's own tools: its mail reaches god" "wait_for \"grep -q 'hello from pi' '$E/fakeclaude-god.log'\"" || screen
$SB fire pia >/dev/null; sleep 1
check "fire leaves no process behind" "! pgrep -f 'run --hive $H pia' >/dev/null"
exit $fail
