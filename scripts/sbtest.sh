#!/usr/bin/env bash
# Isolated herdr test server for sb development.
#
# It runs `herdr --session sbtest server` (SBTEST_SESSION names another) with HOME pointed at a scratch
# directory, so its config, sockets, plugins and agent manifests are separate
# from the user's own herdr (linked plugins are global per HOME; the user's
# default session is never touched).
#
#   scripts/sbtest.sh up      start it (idempotent), print the socket
#   scripts/sbtest.sh env     print `export` lines for the test environment
#   scripts/sbtest.sh down    stop and delete the session
#   scripts/sbtest.sh herdr … run the herdr CLI against it
set -euo pipefail
SBTEST_HOME=${SBTEST_HOME:-/tmp/sbhome}
SESSION=${SBTEST_SESSION:-sbtest}
SOCK="$SBTEST_HOME/.config/herdr/sessions/$SESSION/herdr.sock"
h() { HOME="$SBTEST_HOME" herdr --session "$SESSION" "$@"; }

case "${1:-}" in
  up)
    mkdir -p "$SBTEST_HOME/.config/herdr"
    [ -f "$SBTEST_HOME/.config/herdr/config.toml" ] || printf 'onboarding = false\n' >"$SBTEST_HOME/.config/herdr/config.toml"
    if ! h workspace list >/dev/null 2>&1; then
      HOME="$SBTEST_HOME" setsid herdr --session "$SESSION" server </dev/null >"$SBTEST_HOME/server.log" 2>&1 &
      for _ in $(seq 1 60); do h workspace list >/dev/null 2>&1 && break; sleep 0.25; done
    fi
    h workspace list >/dev/null
    echo "$SOCK"
    ;;
  env)
    echo "export HOME=$SBTEST_HOME HERDR_SOCKET_PATH=$SOCK SB_TEST_SOCKET=$SOCK SB_OFFICE=${SB_OFFICE:-default}"
    ;;
  down)
    h session stop "$SESSION" >/dev/null 2>&1 || HOME="$SBTEST_HOME" herdr session stop "$SESSION" >/dev/null 2>&1 || true
    HOME="$SBTEST_HOME" herdr session delete "$SESSION" >/dev/null 2>&1 || true
    echo stopped
    ;;
  herdr)
    shift; h "$@"
    ;;
  *)
    echo "usage: $0 up|env|down|herdr …" >&2; exit 2
    ;;
esac
