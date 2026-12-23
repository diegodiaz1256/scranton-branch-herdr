[← Documentation](README.md)

# Architecture and how it works

## Architecture

```mermaid
flowchart LR
    human(["You"])
    subgraph herdr["herdr (terminals, panes, agent states, toasts)"]
        ui["sidebar · actions · Office: dashboard"]
        events["events: pane.agent_status_changed"]
    end
    subgraph sbproc["sb, outside every sandbox"]
        router["sb route (no daemon)"]
        sup["sb run: one supervisor per agent"]
        gw["office gateway: sb mcp-gateway"]
    end
    subgraph office["an office: hive on disk"]
        mail[("mail: inbox / outbox")]
        mem[("memory.db · research/ · board.md")]
        ctl[("controls: guard.json, mcp.json, role.json")]
    end
    subgraph agents["agents, each in its own OS sandbox"]
        god["god (orchestrator)"]
        w1["worker: jim"]
        w2["worker: pam"]
    end
    secrets[("secrets/office (0600): keys, vault, policy, connectors")]
    ext["outside: model APIs, git remotes, Docker, MCP servers, web"]

    human --> ui --> sbproc
    events --> router --> mail
    router -- "agent.prompt wakes idle agents" --> agents
    sup -- "starts and watches" --> agents
    agents -- "sb mcp: hive_send, hive_reply, memory_*" --> mail
    agents -- "per-agent token" --> gw
    gw --> secrets
    gw --> ext
    sup -- "git, Docker, SSH relays" --> ext
    ctl -. "read-only to agents" .- agents
```

herdr owns the terminals. `sb` is one binary that herdr runs on events and
actions: it writes each agent's folder and config, starts the agent's CLI in
a pane under a supervisor, moves mail between agents and wakes them, and
runs the office's gateway, which holds every key. Agents only ever see their
own folder, the hive's shared parts and the tools sb gives them. Details:
[How it works](#how-it-works).

## How it works

| Piece | What it does |
|---|---|
| `sb hire` / `sb orchestrator` | Writes the agent's folder and config, opens a pane with `layout.apply`, starts the CLI with `agent.start`. A name that is already live is adopted, never started twice. A slow start is adopted, not retried. |
| OS sandbox | Claude Code uses its own sandbox, configured in `settings.json` (`failIfUnavailable`, no unsandboxed commands, `denyWrite` on control files, keys hidden). Other CLIs run inside bubblewrap on Linux or sandbox-exec on macOS; their supervisor (`sb run`) stays outside. Without a sandbox, sb fails closed. herdr's own socket and folder are hidden from every agent: whoever can talk to herdr can type into any pane. A wrapped CLI gets a socket that only lists agents, shows toasts and reports on its own pane. |
| `sb hook claude`, `codex`, `gemini` | PreToolUse runs the tool guard: path containment, control files, other agents' folders, and git. It fails closed when the policy is unreadable, and refuses the shell when there is no OS sandbox. PostToolUse, UserPromptSubmit and SessionStart steer new mail into the running turn. Stop never blocks. It also feeds the activity and the cost ledger. |
| Hive mail | Uses Scranton Branch's on-disk layout and message format. Ids come from a monotonic sequence, and outboxes are routed oldest first. |
| Router | Runs `sb route` from herdr's `[[events]]` hook on every agent state change, so there is no daemon. It moves outboxes to inboxes, wakes idle agents with `agent.prompt`, and puts the inbox count in the sidebar. A burst of events runs one pass at a time: a pass that finds another running leaves a mark and exits, and the running one makes one more pass for all of them (`hive/.route.lock`). `sb watch` does the same job without the plugin. |
| `sb mcp` | Gives each agent the tools `hive_reply`, `hive_send`, `hive_inbox`, `hive_start`, `hive_done`, `hive_roster`, `memory_wakeup`, `memory_search`, `memory_remember` and `task_cancel`. God also gets `hire_request`, `temp_request`, `archive_request` and `schedule`; an agent with a temp quota gets the two for temps. |
| Shared memory | `memory.db`, SQLite with an FTS5 index in the hive (pure Go), always there; and, when MemPalace is installed, a semantic palace per office (`hive/palace`). See [Semantic memory](skills-and-memory.md#semantic-memory-mempalace). |
| Connectors | The office's MCP servers and REST APIs, kept outside the hive in `~/.local/state/scranton-branch-herdr/secrets/<office>/connectors.json` (0600, hidden from every agent by the sandbox and the guard; an older `hive/connectors.json` is moved there). Keyed ones run behind the office's MCP gateway (`sb mcp-gateway`); agents reach them through `sb connector-exec <id>` with a per-agent token and never hold a key. See Connectors. |

Offices live in `~/.local/state/scranton-branch-herdr/<session>/`: the
`default` office in `hive/`, the others in `offices/<name>/hive/`, and the
workspace bindings plus the open office in `offices.json`. To put them
elsewhere, set `SB_HOME`. `SB_OFFICE=<name>` picks an office for one
command, and `SB_HIVE` points at a hive directly.

Agent panes run `~/.local/bin/sb` when it exists. `scripts/build.sh --install`,
which herdr runs when it installs the plugin, refreshes a copy there, because
on WSL a repo under `/mnt/c` is slow to start from. A plain `build.sh` only
builds `bin/sb`.

Each agent writes only in its working folder, its own hive folder, the
hive's `research/` and the temp dir. God can also write `board.md` and
`tasks.json`. Other agents' folders and the hive root are never writable.
Every config that a CLI loads automatically from the agent's folder is
wiped and rewritten on each start. Claude runs with `--setting-sources user
--strict-mcp-config`, so it ignores project settings and project MCP files
that someone else staged.
