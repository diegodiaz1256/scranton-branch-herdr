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

From herdr's command palette you can run the plugin action **Start the
orchestrator**. The plugin also has three popups (`hire`, `status` and
`memory`), which you open with `herdr plugin pane open --plugin
scranton-branch --entrypoint status`. To bind them to keys, add this to
`config.toml`:

```toml
[[keys.command]]
key = "prefix+o"
type = "plugin_action"
command = "scranton-branch.orchestrator"
description = "start the orchestrator"
```

To show each agent's unread mail in the sidebar, use the `$sb_inbox` token
in `[ui.sidebar.agents] rows`. `$sb_role` and `$sb_sandbox` are also set.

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
