# scranton-branch-herdr

A [herdr](https://herdr.dev) plugin that brings Scranton Branch's team layer
to herdr's TUI: an orchestrator (god), hive mail between agents, a tool
guard, an OS sandbox for every agent, shared memory and connectors.

It is one static Go binary, `sb` (about 8 MB, CGO off), with no Node,
Electron, Python or resident daemon. herdr does the terminals, panes, agent
states, safe prompt delivery, notifications and restore. `sb` adds only what
herdr lacks.

## Install

You need herdr 0.9.5 or later on Linux, WSL or macOS, and Go to build.

```sh
git clone <this repo> scranton-branch-herdr && cd scranton-branch-herdr
./scripts/build.sh                 # -> bin/sb
herdr plugin link "$PWD"           # plugins are global to your user
```

On Linux and WSL, agents need bubblewrap. sb refuses to start an agent
without an OS sandbox:

```sh
sudo apt install -y bubblewrap socat     # Fedora: dnf, Arch: pacman -S
bin/sb sandbox                           # shows what agents will get
```

Optional: `herdr integration install claude` lets herdr resume Claude
sessions after a server restart.

## Use

Run these from a pane inside herdr, or set `HERDR_SESSION` or
`HERDR_SOCKET_PATH`.

```sh
sb orchestrator --cwd ~/project          # god, in its own tab
sb hire jim --role "backend dev" --cwd ~/project
sb hire pam --kind codex --role tester   # any herdr agent kind
sb send god "Plan the auth refactor and split it between jim and pam"
sb status                                # roster, herdr state, inbox
sb memory search jwt
sb connectors add github --agent jim --env GITHUB_TOKEN=... -- npx -y @modelcontextprotocol/server-github
```

## Manage it from herdr's UI

Everything is a plugin action, so it shows up in herdr's command palette
(titles start with "Office:") and can be bound to keys. Actions that need
input open a small popup that asks one thing and closes. The roster also
lives in herdr's sidebar, and one view gathers everything: **Office: manage**.

| Action (`scranton-branch.<id>`) | Context | What it does |
|---|---|---|
| `manage` | workspace, pane | The Office view (below) |
| `orchestrator` | workspace | Starts god in the focused folder; a toast if it already runs |
| `hire` | workspace | Popup: name, engine, role, goal, folder |
| `message-god` | workspace, selection | Popup with one line for god; with a selection, sends it as is |
| `message-agent` | pane, selection | Same, to the agent in the focused pane |
| `inbox` | pane, workspace | Unread mail of the focused agent; on any other pane, yours |
| `fire` | pane | Confirm, then closes the agent's pane and moves its folder to `hive/archive/` |
| `status` | workspace | Roster, herdr state, inbox counts |
| `memory` | workspace | Search or add shared memory |
| `connectors` | workspace | List, add (`id command...` or `id https://url`), remove (`-id`) |
| `stop-all` | workspace | Confirm, then closes every agent's pane (folders and mail stay) |

### Office: manage

A large popup (`sb manage`), refreshed every second: the roster (god first;
agent, role, engine/model, state including `offline`, unread mail plus
queued chat, sandbox, current task) and the latest messages for you. Keys
on the selected row:

| Key | Does |
|---|---|
| ↑ ↓ / j k | select |
| Enter | focus the agent's pane (closes the view) |
| m | message: typed into its session as chat; offline agents start first |
| i | its inbox |
| r | offline: restart, resuming the session; idle: restart and continue (confirm) |
| f | fire (confirm) |
| a / o | hire / start or resume the orchestrator |
| s / c | shared memory / connectors |
| x | stop every agent (confirm) |
| q / Esc | close |

### Agent panes never drop to a shell

Each agent pane runs `sb run <name>`, a small supervisor. If the CLI exits
(`/exit`, Ctrl-D, a crash) it starts it again resuming the same session
(Claude: `--resume <id>`), at most 3 times in 5 minutes before it asks.
Press `q` or Ctrl-C during the 2-second pause to really quit: the agent goes
offline, and a message to it (or `r` in the manage view, or `sb restart`)
brings it back, resumed. You talk to an agent in its own pane; hive mail is
only for agent-to-agent work.

What herdr shows natively:

- Sidebar tokens on each agent's pane: `$sb_role`, `$sb_inbox` (unread
  mail), `$sb_task` (its oldest unanswered request) and `$sb_sandbox`. The
  plugin's agent view sorts agents with mail first.
- Toasts: mail written to `human` or flagged `needs_human` (it also lands in
  `hive/human/inbox`, read with the `inbox` action or `sb inbox human`), and
  a stalled office.
- herdr's own agent states (idle, working, blocked, done) and notifications.

Suggested `~/.config/herdr/config.toml` (back it up first, then run `herdr
config check` and reload with prefix+shift+r). These keys do not collide
with herdr 0.9.5's defaults:

```toml
[[keys.command]]
key = "prefix+d"
type = "plugin_action"
command = "scranton-branch.manage"
description = "office: manage"

[[keys.command]]
key = "prefix+shift+o"
type = "plugin_action"
command = "scranton-branch.orchestrator"
description = "office: start the orchestrator"

[[keys.command]]
key = "prefix+a"
type = "plugin_action"
command = "scranton-branch.hire"
description = "office: hire an agent"

[[keys.command]]
key = "prefix+m"
type = "plugin_action"
command = "scranton-branch.message-god"
description = "office: message the orchestrator"

[[keys.command]]
key = "prefix+shift+m"
type = "plugin_action"
command = "scranton-branch.message-agent"
description = "office: message the focused agent"

[[keys.command]]
key = "prefix+i"
type = "plugin_action"
command = "scranton-branch.inbox"
description = "office: inbox (focused agent, or yours)"

[[keys.command]]
key = "prefix+shift+f"
type = "plugin_action"
command = "scranton-branch.fire"
description = "office: fire the focused agent"

[[keys.command]]
key = "prefix+shift+s"
type = "plugin_action"
command = "scranton-branch.status"
description = "office: status"

[[keys.command]]
key = "prefix+y"
type = "plugin_action"
command = "scranton-branch.memory"
description = "office: shared memory"

[[keys.command]]
key = "prefix+shift+c"
type = "plugin_action"
command = "scranton-branch.connectors"
description = "office: connectors"

# Sidebar: unread mail next to the name, role and current task below.
[ui.sidebar.agents]
rows = [["state_icon", "agent", "$sb_inbox"], ["$sb_role", "$sb_task"]]
```

`stop-all` has no key on purpose: run it from the palette.

## How it works

| Piece | What it does |
|---|---|
| `sb hire` / `sb orchestrator` | Writes the agent's folder and config, opens a pane with `layout.apply`, starts the CLI with `agent.start`. A name that is already live is adopted, never started twice. A slow start is adopted, not retried. |
| OS sandbox | Claude Code uses its own sandbox, configured in `settings.json` (`failIfUnavailable`, no unsandboxed commands, `denyWrite` on control files, keys hidden). Other CLIs run in a bubblewrap pane on Linux or a sandbox-exec pane on macOS. Without a sandbox, sb fails closed. |
| `sb hook claude` | PreToolUse runs the tool guard: path containment, control files, other agents' folders, and git. It fails closed when the policy is unreadable, and refuses the shell when there is no OS sandbox. PostToolUse, UserPromptSubmit and SessionStart steer new mail into the running turn. Stop never blocks. |
| Hive mail | Uses Scranton Branch's on-disk layout and message format. Ids come from a monotonic sequence, and outboxes are routed oldest first. |
| Router | Runs `sb route` from herdr's `[[events]]` hook on every agent state change, so there is no daemon. It moves outboxes to inboxes, wakes idle agents with `agent.prompt`, and puts the inbox count in the sidebar. `sb watch` does the same job without the plugin. |
| `sb mcp` | Gives each agent the tools `hive_send`, `hive_inbox`, `hive_done`, `hive_roster`, `memory_remember` and `memory_search`. God also gets `hire_request`. |
| Shared memory | One SQLite database with an FTS5 index in the hive (pure Go). |
| Connectors | `connectors.json` lists external MCP servers. Each one is written into the `mcp.json` of the agents allowed to use it, and the CLI loads it natively. |

The hive is in `~/.local/state/scranton-branch-herdr/<session>/hive`. To put
it elsewhere, set `SB_HIVE` or `SB_HOME`.

Each agent writes only in its working folder, its own hive folder, the
hive's `research/` and the temp dir. God can also write `board.md` and
`tasks.json`. Other agents' folders and the hive root are never writable.
Every config that a CLI loads automatically from the agent's folder is
wiped and rewritten on each start. Claude runs with `--setting-sources user
--strict-mcp-config`, so it ignores project settings and project MCP files
that someone else staged.

## Development

```sh
go test ./...                     # unit tests (guard tests ported from Scranton Branch)
scripts/sbtest.sh up              # isolated herdr server: HOME=/tmp/sbhome, session sbtest
scripts/e2e.sh                    # end to end against it, with a fake claude herdr recognises
scripts/sbtest.sh down
```

The test server uses its own HOME, so linking the plugin there never
touches your own herdr.
