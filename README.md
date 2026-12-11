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

Do not let herdr resume sb's agents itself (`herdr integration install
claude` with `resume_agents_on_restore`): herdr would start a bare `claude
--resume`, without sb's `--settings` and `--mcp-config`, so without the
sandbox, the tool guard or the hive tools. sb resumes its agents itself.

## Use

Run these from a pane inside herdr, or set `HERDR_SESSION` or
`HERDR_SOCKET_PATH`.

```sh
sb office new acme --project ~/project   # an office (its own hive), god starts
sb hire jim --role "backend dev"         # works in the office's project
sb hire bob --role reviewer --cwd ~/other-repo
sb hire pam --kind codex --role tester   # any herdr agent kind
sb hire kim --worktree --role "feature X" # its own git worktree, branch sb/kim
sb steer jim "use postgres, not sqlite"  # a note mid-turn (before its mail)
sb halt jim                              # end its current turn; it stays up
sb send god "Plan the auth refactor and split it between jim and pam"
sb status                                # roster, herdr state, inbox
sb memory search jwt
sb connectors add github --agent jim --env GITHUB_TOKEN=... -- npx -y @modelcontextprotocol/server-github
sb office list | open <name> | close     # offices of this herdr session
sb fire jim [--remove-worktree [--force]] # close its pane, archive its folder
sb stop-all                              # stop every agent; data stays
```

**Worktree per agent.** `--worktree` (also `worktree: true` in the
orchestrator's `hire_request`, a y/N question in the interactive hire and
in the hire review's `e` edit, `sb hires edit <name> --worktree on|off`)
gives the agent its own `git worktree` of the folder's repository, on branch
`sb/<name>` from the project's current HEAD (branch and commit are recorded),
outside both the hive and the project; the agent works there. Only offered
when the folder is a git repository with a commit. A re-hire reuses the
registered worktree on `sb/<name>` (a checkout on another branch, or a stray
folder at that path, is refused). If the agent fails to start, a worktree
made for it is removed again, and its new branch too. Firing keeps the
worktree unless asked (`--remove-worktree`, or y in the fire popup);
uncommitted changes block the removal unless `--force`, and the branch is
never deleted. `sb manage` shows the branch in the task column. herdr's own
`worktree.*` API opens a workspace per worktree, which does not fit agents
that live as panes in the office's workspace, so sb runs `git worktree`
itself.

### Offices

Like the original app, each office is its own hive (its own god, workers,
mail and memory), named after a project and bound to a herdr workspace.
**Nothing starts when herdr opens.** The startup hook only restores the
sidebar view. After a herdr server restart, herdr 0.9.5 brings agent
panes back as plain shells (it does not re-run their command); `Office:
open` (or a message to an agent) starts them again in fresh panes,
resumed. A pane whose `sb run` herdr does re-run shows one line,
`god · office acme — press Enter to resume, q to close`, and waits.
It starts when you press Enter, when you message it, or when you open its
office.

- **Office: open…** (palette, or `sb office open`) lists the offices with
  their agent count and last use, plus `n` for a new one (name and project
  folder). Opening one binds the focused workspace to it and starts or
  resumes its orchestrator.
- **Office: close** stops the office's agents. Folders, mail and memory
  stay.
- Every other action uses the office of the focused workspace. With none,
  it opens the picker first. There is no hidden default office.
- The office from before offices existed is listed as `default`.
- One office runs at a time, because herdr agent names are unique per
  server. Opening another one asks to close the running one first.

The orchestrator works in its own hive folder, never in `$HOME`. sb
accepts Claude's trust dialog for that folder in Claude's config
(`projects[<dir>].hasTrustDialogAccepted`). It does this only for folders
sb owns. Workers work in the folder you give them, else in the office's
project. Claude asks once to trust a project folder of yours, as usual.


### Engines

| Engine | Guard and mail hooks | sb MCP and connectors | Restart resumes |
|---|---|---|---|
| claude | `--settings` (Claude Code hooks) | `--mcp-config` | its session id |
| codex | its own `CODEX_HOME` (`agents/<name>/.codex`, your login linked in, your `config.toml` copied, never changed) | `[mcp_servers]` there | `codex resume --last` (its home holds only its sessions) |
| gemini | `GEMINI_CLI_SYSTEM_SETTINGS_PATH` (your `~/.gemini` untouched) | `mcpServers` there | `--resume`, when the CLI has it |
| grok, copilot, cursor, crush, agy, pi | none yet: the OS sandbox around the pane is the fence | none | its own session id once herdr reports it (`--resume` / `--session` / `--conversation`); until then a fresh session, said in the pane |
| others (opencode, qwen, kimi...) | none | none | a fresh session, said in the pane |

`sb halt <name>` ends an agent's turn: through its
hook for claude, codex and gemini, with Ctrl-C from its supervisor for the
others. `sb steer <name> <text>` hands a working agent a note: the next
hook step adds it before the agent's mail (at most 20 waiting); an idle agent
gets it as its next prompt.
### Hire requests

When an agent (god, usually) asks for a new agent with `hire_request`, nothing
starts until you decide. You get a toast ("Hire request: pam (tester)") and the
request waits at the top of **Office: manage** (prefix+d, or the
**Office: review hires** action): `y` approve, `n` reject (with a reason,
which goes back to the requester as `act=refuse`), `e` edit the role, engine or
folder first, `Y` approve all. From a shell: `sb hires list|approve|reject|edit|auto`.
`sb hires auto on` (office.json `auto_approve_hires`) lets god's requests start
at once. Approved agents get the same sandbox and guard as any other. An agent
can only ask for a folder inside the office's project; `/`, your home folder
and the hive are always refused.

## Manage it from herdr's UI

Everything is a plugin action, so it shows up in herdr's command palette
(titles start with "Office:") and can be bound to keys. Actions that need
input open a small popup that asks one thing and closes. The roster also
lives in herdr's sidebar, and one view gathers everything: **Office: manage**.

| Action (`scranton-branch.<id>`) | Context | What it does |
|---|---|---|
| `open` | workspace, pane | Pick an office or make a new one (see Offices) |
| `close` | workspace, pane | Confirm, then stops the office's agents (data stays) |
| `manage` | workspace, pane | The Office view (below) |
| `orchestrator` | workspace | Starts or resumes the office's god; a toast if it already runs |
| `hire` | workspace | Popup: name, engine, role, goal, folder |
| `message-god` | workspace, selection | Popup with one line for god; with a selection, sends it as is |
| `message-agent` | pane, selection | Same, to the agent in the focused pane |
| `inbox` | pane, workspace | Unread mail of the focused agent; on any other pane, yours |
| `fire` | pane | Confirm, then closes the agent's pane and moves its folder to `hive/archive/` |
| `status` | workspace | Roster, herdr state, inbox counts |
| `memory` | workspace | Search or add shared memory |
| `connectors` | workspace | List, add (`id command...` or `id https://url`), remove (`-id`) |
| `stop-all` | workspace | Confirm, then closes every agent's pane (folders and mail stay) |
| `review-hires` | workspace | Opens Office: manage on the pending hire requests |

### Office: manage

A large popup (`sb manage`), refreshed every second, for the focused
workspace's office (its name in the header; the picker first if there is
none): the roster (god first;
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
| O | switch office (the picker) |
| s / c | shared memory / connectors |
| x | stop every agent (confirm) |
| q / Esc | close |

The roster scrolls to keep the selection visible, columns follow the popup's
width (narrow popups drop sandbox, then engine), and the key help wraps.

Messages from you (`m`, the message actions, `sb send`) are one chat turn:
newlines become spaces and text past 4000 characters is cut, with a
warning. In every popup Esc cancels at once; folders accept `~` and paths
relative to the focused pane's folder.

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
key = "prefix+u"
type = "plugin_action"
command = "scranton-branch.open"
description = "office: open (pick an office)"

[[keys.command]]
key = "prefix+shift+u"
type = "plugin_action"
command = "scranton-branch.close"
description = "office: close"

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
| Connectors | The office's external MCP servers, kept outside the hive in `~/.local/state/scranton-branch-herdr/secrets/<office>/connectors.json` (0600, hidden from every agent by the sandbox and the guard; an older `hive/connectors.json` is moved there). A local server runs as `sb connector-exec <id>`, which injects its env (tokens) at start from that agent's own 0600 copy, so no token is written into the hive. A remote server's headers go into the agent's own `mcp.json` (0600, hidden from the other agents). |

Offices live in `~/.local/state/scranton-branch-herdr/<session>/`: the
`default` office in `hive/`, the others in `offices/<name>/hive/`, and the
workspace bindings plus the open office in `offices.json`. To put them
elsewhere, set `SB_HOME`. `SB_OFFICE=<name>` picks an office for one
command, and `SB_HIVE` points at a hive directly.

Agent panes run `~/.local/bin/sb` when it exists. `scripts/build.sh`
refreshes a copy there, because on WSL a repo under `/mnt/c` is slow to
start from.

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
