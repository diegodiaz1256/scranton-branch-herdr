# scranton-branch-herdr: design plan

A herdr plugin that brings Scranton Branch's capabilities into herdr's TUI:
an orchestrator, a hive, shared memory, connectors, tool guard and a cost
breaker. Light and fast: one static Go binary (`sb`), no Node, no Electron,
no Python, no visual office.

Target: herdr 0.9.5 (socket protocol 22), plugin v1. Runs on Linux, macOS
and WSL, next to the herdr server.

## Principles

1. herdr's core does everything it already can: terminals, panes,
   persistence, agent state (idle, working, blocked, done), safe prompt
   delivery (`agent.prompt` with wait), worktrees, notifications, SSH
   machines.
2. `sb` adds only what herdr lacks, in one binary under ~15 MB that starts in
   milliseconds.
3. No resident runtime other than one small `sb daemon` (Go, a few MB of
   RAM). Everything else runs on demand: hooks, MCP, actions.
4. The on-disk hive layout and the agent-facing protocol stay compatible with
   Scranton Branch, so agents behave the same and the protocol docs can be
   reused.

## Components

`sb` is one binary with subcommands:

| Subcommand | Role | Replaces in Scranton Branch |
|---|---|---|
| `sb daemon` | Subscribes to herdr events over the socket. Routes hive mail outbox to inbox, wakes idle agents with `agent.prompt`, applies the breaker, reports sidebar metadata. Started by `[[startup]]`, with a pidfile so only one runs. | `hive.ts` router, `workerWake.ts`, `breaker.ts`, renderer `useHive` / queue delivery |
| `sb hook <provider> <event>` | Provider lifecycle hooks (Claude Code, Codex, Gemini, OpenCode...): PreToolUse tool guard, PostToolUse, Stop, UserPromptSubmit (mid-turn steer), session reporting to herdr (`pane.report_agent_session`). | Node hook shims (`cth-hook`...), `hooks.ts` HTTP hook server, `toolGuard.ts` |
| `sb mcp` | A stdio MCP server each agent loads: hive tools (send, inbox, done, tasks), shared memory (remember, recall, search), hire request. | `listsMcp.ts`, `mcpGateway.ts` (for our own tools), `memory.ts` |
| `sb agent hire/start/stop` | Creates a pane, writes the agent's config (hooks, MCP servers, role prompt), starts the CLI with `herdr agent start`, registers it in the hive. | `hire.ts`, `workerLaunch.ts`, `spawnAgentCore`, `pty.ts` |
| `sb orchestrator` | Starts the orchestrator agent (the GOD role) in its own pane with its protocol docs. | GOD boot in `useHive` |
| `sb ui status\|memory\|connectors\|tasks` | Small ANSI views for herdr popups: agents and state, tasks, memory search, connectors. | Pro views (no office) |
| `sb connectors` | Reads `connectors.toml` and writes each agent's MCP config (`.mcp.json`, Codex `config.toml`, etc.) so external connectors (GitHub, Slack, filesystem, any MCP server) load natively in the CLI. | `mcpServers.ts`, `integrations*.ts` |
| `sb cost` | Reads provider transcripts (paths come from hook payloads) and totals cost per agent from a pricing table. | `transcript.ts`, `usage.ts`, `pricing.ts`, `db.ts` |

Storage: plain files in the hive, plus one SQLite database (pure Go
`modernc.org/sqlite`, no CGO) for memory (FTS5), cost and the event log.

## What herdr replaces (nothing of ours runs for these)

| Scranton Branch | herdr |
|---|---|
| node-pty PTY manager, xterm, terminal pool | Panes, tabs, workspaces |
| Screen scraping for idle, busy or limit | `agent.get` and `pane.agent_status_changed` events |
| Typing gate and message queue | `agent.prompt` with wait |
| Restore team, resume | herdr persistence plus `pane.report_agent_session` with `resume_argv` |
| Worktrees | `worktree.create` / `worktree.remove` |
| Notifications, "needs you" | `notification.show`, the blocked state |
| Remote office, SSH relay | `herdr --machine` |
| Floor UI | herdr TUI, sidebar metadata via `pane.report_metadata` |

## Plugin manifest

```toml
id = "scranton-branch"
name = "Scranton Branch"
version = "0.1.0"
min_herdr_version = "0.9.5"
description = "Orchestrator, hive, shared memory and connectors for herdr agents"
platforms = ["linux", "macos"]

[[build]]
command = ["./scripts/build.sh"]   # go build, or download a release binary

[[startup]]
command = ["./bin/sb", "daemon", "--ensure"]

[[actions]]
id = "orchestrator"
title = "Start the orchestrator"
contexts = ["workspace"]
command = ["./bin/sb", "orchestrator"]

[[actions]]
id = "hire"
title = "Hire an agent"
contexts = ["workspace"]
command = ["./bin/sb", "agent", "hire", "--interactive"]

[[panes]]
id = "status"
title = "Office status"
placement = "popup"
command = ["./bin/sb", "ui", "status"]

[[panes]]
id = "memory"
title = "Shared memory"
placement = "popup"
command = ["./bin/sb", "ui", "memory"]

[[panes]]
id = "connectors"
title = "Connectors"
placement = "popup"
command = ["./bin/sb", "ui", "connectors"]
```

## Lessons from the field report (build them in from day one)

- Mail order: ids minted by a monotonic sequence and outboxes routed sorted,
  so order per sender is guaranteed. Nudges list messages oldest first, with
  the rule that a later message wins and a cancel never reverts finished or
  approved work without asking.
- Mid-turn mail: delivered through the UserPromptSubmit/PostToolUse steer,
  never typed into a busy pane.
- Hook availability: the hook is the `sb` binary itself, run locally, so it
  has no network hop or single bridge to clog. If the daemon is down, the
  guard still decides locally.
- Probes: a timeout is "could not check", never "not installed".
- Hire: one agent id per hire request. A slow start is adopted, not orphaned
  and retried.
- No placeholder files in other agents' folders.

## Steps

1. Repo, Go module, `sb` skeleton, herdr socket client (NDJSON, request/
   response plus `events.subscribe`), tests against an isolated
   `herdr --session sbtest`.
2. `sb agent hire/start` and `sb orchestrator`: panes, per-agent config,
   herdr agent start, registry.
3. Hive: mail format compatible with Scranton Branch, `sb daemon` router,
   wake via `agent.prompt`, sidebar metadata.
4. `sb hook` for Claude Code first (PreToolUse guard, Stop, UserPromptSubmit
   steer), then Codex, Gemini, OpenCode.
5. `sb mcp`: hive tools and shared memory (SQLite FTS5).
6. `sb connectors` and `sb cost` with the breaker.
7. `sb ui` popups, manifest, `scripts/build.sh`, README, install with
   `herdr plugin link`.

## Open risks

- Plugin v1 is an "early interface" in herdr's docs; pin `min_herdr_version`.
- Porting toolGuard rules and the protocol docs is the largest piece of work.
  Read the TypeScript sources and port them, without reinventing them.
- Go is not installed in WSL. It installs user-level into `~/.local/opt/go`
  with no sudo and no dotfile edits.

## Revision 1 (during the build): purity first, sandbox and guard are musts

The user asked for "lo más puro que puedas pero con sandbox y toolsafe" and
"aprovecha el core de herdr al máximo". So:

- New step order: 1 socket client; 2 agent start in a sandboxed pane plus the
  tool guard hook; 3 hive mail; 4 memory MCP; 5 connectors; 6 the rest
  (cost/breaker, popups) only if time allows.
- No resident daemon unless something truly needs one (see "Daemon" below).
- Before writing any piece of `sb`, check whether a herdr primitive already
  does it (table below).

### Facts found in herdr 0.9.5 that change the design

- Plugins are global per user (`~/.config/herdr`), not per session: `herdr
  plugin link` in a test would also arm the user's default session. Tests run
  a fully separate server instead: `HOME=/tmp/sbhome herdr --session sbtest
  server` (headless; `scripts/sbtest.sh`).
- `tab.create` and `pane.split` take no command; `layout.apply` does (argv,
  env, cwd per pane), and the command is kept in the layout.
- `agent.start` needs a shell at its prompt in the pane and a CLI herdr
  recognises (by process and screen manifest); it then types the agent argv.
- `pane.agent_status_changed` subscriptions need a `pane_id` (no global
  status stream over the socket).
- `pane.report_agent_session.resume_argv[0]` must be a plain command name,
  not a path.
- Claude Code, Codex... state comes from herdr's screen detection; the herdr
  integrations only report session identity (for restore).
