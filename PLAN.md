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
3. No resident runtime: the router is `sb route`, run by herdr's
   `[[events]]` hook on each agent state change. Everything runs on
   demand: hooks, MCP, actions, popups.
4. The on-disk hive layout and the agent-facing protocol stay compatible with
   Scranton Branch, so agents behave the same and the protocol docs can be
   reused.

## Components

`sb` is one binary with subcommands:

| Subcommand | Role | Replaces in Scranton Branch |
|---|---|---|
| `sb route` | One router pass, run by the `[[events]]` hook on `pane.agent_status_changed` (`sb watch` without the plugin). Routes hive mail outbox to inbox, wakes idle agents with `agent.prompt`, reports sidebar metadata, counts the cost of sandboxed Codex and Gemini agents, starts the background memory passes. No daemon. | `hive.ts` router, `workerWake.ts`, `breaker.ts`, renderer `useHive` / queue delivery |
| `sb hook <provider>` | Lifecycle hooks of Claude Code, Codex and Gemini (the event is in the payload): PreToolUse tool guard, PostToolUse and UserPromptSubmit (mid-turn steer), Stop, SessionStart; activity, cost and breaker. Other CLIs have no hook. | Node hook shims (`cth-hook`...), `hooks.ts` HTTP hook server, `toolGuard.ts` |
| `sb mcp` | A stdio MCP server each agent loads: hive tools (reply, send, inbox, done, roster), shared memory (wakeup, search, remember), hire request for the orchestrator. | `listsMcp.ts`, `mcpGateway.ts` (for our own tools), `memory.ts` |
| `sb hire`, `sb restart`, `sb fire`, `sb stop-all`, `sb run` | Creates a pane, writes the agent's config (hooks, MCP servers, role prompt), starts the CLI with `herdr agent start`, registers it in the hive. | `hire.ts`, `workerLaunch.ts`, `spawnAgentCore`, `pty.ts` |
| `sb orchestrator` | Starts the orchestrator agent (the GOD role) in its own pane with its protocol docs. | GOD boot in `useHive` |
| `sb manage`, `sb popup`, `sb status`, `sb memory`, `sb office`, `sb hires` | The Office: manage view and the small popups behind the plugin actions (`sb action <id>`): roster and state, offices, hire review, inbox, memory search, connectors. | Pro views (no office) |
| `sb connectors` | The office's MCP servers and REST APIs, with grants per agent (full or read-only). Writes each agent's MCP config (Claude, Codex, Gemini); keyed connectors run behind `sb mcp-gateway`, so no agent holds a key. | `mcpServers.ts`, `integrations*.ts` |
| `sb cost`, `sb limits` | Cost per agent from the session files of Claude, Codex and Gemini; caps, the runaway breaker and provider usage limits (Revision 4). | `transcript.ts`, `usage.ts`, `pricing.ts`, `db.ts` |

Storage: plain files in the hive, plus a SQLite database (pure Go
`modernc.org/sqlite`, no CGO) for memory (FTS5) and one for cost. The event
log is a file, `log.jsonl`.

## What herdr replaces (nothing of ours runs for these)

| Scranton Branch | herdr |
|---|---|
| node-pty PTY manager, xterm, terminal pool | Panes, tabs, workspaces |
| Screen scraping for idle, busy or limit | `agent.get` and `pane.agent_status_changed` events |
| Typing gate and message queue | `agent.prompt` with wait |
| Restore team, resume | herdr persistence for the panes; `sb run` resumes the CLI |
| Worktrees | nothing: `worktree.create` opens a workspace per worktree, so sb runs `git worktree` (`sb hire --worktree`) |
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
command = ["./scripts/build.sh", "--install"]   # go build, or download a release binary

[[startup]]
command = ["./bin/sb", "init"]          # silent: restores the sidebar view

[[events]]
on = "pane.agent_status_changed"
command = ["./bin/sb", "route"]         # the router: no daemon

[[actions]]                             # one per id in `sb action`
id = "manage"
title = "Office: manage (roster, notes, per-agent actions)"
contexts = ["workspace", "pane"]
command = ["./bin/sb", "action", "manage"]

[[panes]]                               # popups opened by the actions
id = "hire"
title = "Hire an agent"
placement = "popup"
command = ["./bin/sb", "hire", "--interactive"]
```

The full, current manifest is `herdr-plugin.toml`.

## Lessons from the field report (build them in from day one)

- Mail order: ids minted by a monotonic sequence and outboxes routed sorted,
  so order per sender is guaranteed. Nudges list messages oldest first, with
  the rule that a later message wins and a cancel never reverts finished or
  approved work without asking.
- Mid-turn mail: delivered through the UserPromptSubmit/PostToolUse steer,
  never typed into a busy pane.
- Hook availability: the hook is the `sb` binary itself, run locally, so it
  has no network hop or single bridge to clog. If the router is not running, the
  guard still decides locally.
- Probes: a timeout is "could not check", never "not installed".
- Hire: one agent id per hire request. A slow start is adopted, not orphaned
  and retried.
- No placeholder files in other agents' folders.

## Steps

1. Repo, Go module, `sb` skeleton, herdr socket client (NDJSON, request/
   response plus `events.subscribe`), tests against an isolated
   `herdr --session sbtest`.
2. `sb hire` and `sb orchestrator`: panes, per-agent config,
   herdr agent start, registry.
3. Hive: mail format compatible with Scranton Branch, `sb route` router,
   wake via `agent.prompt`, sidebar metadata.
4. `sb hook` for Claude Code first (PreToolUse guard, Stop, UserPromptSubmit
   steer), then Codex and Gemini. OpenCode: not built.
5. `sb mcp`: hive tools and shared memory (SQLite FTS5).
6. `sb connectors`; `sb cost` and the breaker (built later, Revision 4).
7. Popups and `sb manage`, manifest, `scripts/build.sh`, README, install with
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

### herdr primitive used for X

| Need | herdr primitive |
|---|---|
| Agent identity, hive ids | herdr agent names (`[a-z][a-z0-9_-]{0,31}`); the hive folder is `agents/<name>` |
| Live roster and state | `agent.list` / `agent.get` (idle, working, blocked, done) |
| Launch | `layout.apply` (new tab, pane with argv, env, cwd: the sandbox wrapper goes here) + `agent.start --kind` |
| Wake an idle agent | `agent.prompt` (bracketed paste aware, refuses a blocked agent) |
| Router trigger | plugin `[[events]] on = "pane.agent_status_changed"` runs `sb route` (verified in sbtest: herdr runs it on every state change) |
| Startup | `[[startup]]` runs `sb init` once (hive, `agent.view.set`, pending mail) |
| Sidebar | `pane.report_metadata` (`display_agent`, tokens `sb_inbox`, `sb_role`, `sb_sandbox`), `agent.view.set` |
| Human in the loop | herdr's blocked state and its notifications; no ASK queue of ours |
| Popups and actions | `[[panes]] placement = "popup"`, `[[actions]]`, keybindings to plugin actions |
| Restore | none: `sb run` resumes the CLI; herdr's own Claude integration would start it without sb's sandbox and guard |
| Remote machines | `herdr --machine` (nothing of ours) |

### Built because herdr lacks it

| Piece | Why |
|---|---|
| Hive mail (files) and the router | herdr has no agent-to-agent messaging. Files stay the durable log and the delivery format compatible with Scranton Branch. herdr only delivers the wake prompt. |
| Mail steer in hooks | herdr never types into a busy pane (correctly). Mid-turn mail must enter through the CLI's own hook (PostToolUse/UserPromptSubmit additionalContext). |
| Tool guard (`sb hook`) | herdr does not inspect tool calls. |
| OS sandbox wrapper | herdr does not sandbox panes. |
| Shared memory (SQLite FTS5) | herdr has no storage API (plugin v1). |
| Connectors | herdr does not manage agents' MCP config. |

### Daemon

None. The router runs from herdr's event hook (a few ms per run, flock
serialised) and also from the unsandboxed Claude hook at Stop and from the
MCP server right after a send. `sb watch` exists only for running without
the plugin. herdr's socket subscription to agent status needs a `pane_id`,
so `sb watch` resubscribes when panes come and go.

### Security model (after a review finding)

The PreToolUse guard on a shell command is a fence, not a barrier:
variables, `base64 -d | sh`, script files and archives get past it. So:

- The OS sandbox is the barrier. An agent's writable set is its cwd, its
  own hive folder, `research/`, and for god `board.md` and `tasks.json`.
  The hive root and other agents' folders are never writable. Under
  bubblewrap, `agents/` is mounted read-only and only the agent's own
  folder is reopened.
- Every config a CLI loads automatically from the agent's folder
  (`settings.json`, `mcp.json`, `guard.json`, `.claude/`, `.mcp.json`,
  `.opencode/`, `.pi-agent/`, `.codex/`, `.gemini*`) is wiped and rewritten
  on every start. Claude runs with `--setting-sources user
  --strict-mcp-config`, so a staged project `.claude/settings*.json` or
  `.mcp.json` is never loaded. There is a test for pre-staging.
- Fail closed: no sandbox means no start, unless the human passes
  `--unsafe-no-sandbox`. Even then the guard refuses the shell tool, and
  the guard refuses everything that writes when its policy cannot be read.

## Status (end of the first build)

This section and the ones below it are a record in order of time. What an
earlier one lists as missing may have been built since; each such entry
says so. README.md describes what exists now.

Done and verified end to end in an isolated server (`HOME=/tmp/sbhome
herdr --session sbtest server`) with a fake `claude` that herdr recognises
and that runs the hooks and the MCP server like the real CLI
(`scripts/e2e.sh`, 16 checks):

- Steps 1 to 6 of the revised order: socket client; sandboxed agent start
  plus the guard; hive mail and wake; MCP and memory; connectors; plugin
  manifest, popups and build.

Deviations from the original plan:

- No `sb daemon`. The router uses `[[events]]` instead.
- `connectors.json` (the same shape as `mcpServers`) instead of
  `connectors.toml`, to keep the binary free of a TOML dependency.
- The Stop hook never blocks for mail. Scranton Branch dropped that too
  (`hooks.ts`), and herdr wakes idle agents instead.
- The hive root is not writable for workers. Only god writes `board.md`
  and `tasks.json`, and workers report status to god. In Scranton Branch
  the hive root was writable.
- `hire` is a popup pane rather than an action, because actions have no
  terminal to ask questions in.

Not done:

- `sb cost` and the breaker (built later, Revision 4).
- Hooks for OpenCode and the other CLIs. They run in a bubblewrap or
  sandbox-exec pane with no guard hook, and the OS sandbox is their fence.
  The mail wake works for them, but they get no mid-turn steer. (Codex and
  Gemini got their hooks and MCP servers later, `internal/office/engines.go`.)
- Verifying with a real Claude Code and bubblewrap (done later, see "Real
  end-to-end run"). The test machine (WSL) had neither installed, so the sandboxed path was tested only
  through the generated settings, bwrap argv and Seatbelt profile.
- Our own `resume_argv` restore. (Later `sb run` took over resuming: herdr's
  own Claude integration must not restore sb's agents, see README.)
- `--unsafe-no-sandbox` agents: their pane is plain, so herdr's restore
  re-runs a plain shell.

## Real end-to-end run (Claude Code 2.1.341 on Haiku, bubblewrap 0.6.1)

Isolated HOME and an `sbtest` session. The user's Claude login was copied
(mode 600) into the isolated HOME, with a trimmed `.claude.json` (account,
onboarding done, trust for the demo folder). Their own `~/.claude` was not
written.

god plus two hires on Haiku: alice (implementer) and bob (reviewer).
- The slugify task went through hive mail: implement, review, change request, apply.
- god ran the test itself: `all tests passed`, exit 0.
- A supersede pair (`_`, then a cancel) arrived while alice was busy. Both came in one wake, oldest first, and the later one won.
- A message sent during a `sleep 15` was steered by PostToolUse into the same turn, with no wake.
- The guard refused a write outside the folders, a write to `board.md` and `office.json`, and a write into another agent's folder. Each decision took 6-7 ms.
- Claude's own sandbox refused a shell write the guard allowed (`Read-only file system`).
- Wake latency for an idle agent is about 0.3 s.

What broke, and the fixes:
- `--add-dir` opens a trust dialog that blocks a headless start. The dirs now go only into `permissions.additionalDirectories` in settings.
- Hires asked by the orchestrator got no model. `--model` now exists, the office records it, and `hire_request` inherits it.
- The guard roots include `/tmp`. A hive under `/tmp` was then writable through the file tools. A hive scope check now allows only the agent's own folder and `research/`, plus `board.md` and `tasks.json` for the orchestrator.
- SessionStart marked mail as seen, so a fresh hire was never woken. SessionStart now marks nothing.
- A wake nudge was injected twice: once typed, once by UserPromptSubmit. The wake now marks the mail as steered first.
- From a review lesson, hook timeouts:
  - The hook now has a 30 s timeout in settings.
  - PreToolUse decides within 10 s of process start, or denies.
  - A payload that is oversized (over 8 MiB) or malformed is denied once, never truncated into "allow".

Haiku limits seen:
- alice reported a change to bob instead of god, so god waited. A one-line human message unblocked it.
- bob first refused a sanctioned probe on its own judgment. Good for safety, but the guard never saw the calls.

### Revision 2: a weak model cannot stall the flow

Routing and the office now enforce what the prompt used to ask for.

- **Replies are routed, not addressed.**
  - A message with `in_reply_to` goes to the sender of the message it answers, whatever `to` the model wrote. A different written recipient gets a copy, and the rewrite is logged (`reply-rerouted`).
  - A completion (done / refuse / inform) between workers also reaches god.
  - An answer to an answer (done to a done) is filed and never delivered (`drop: answer-to-answer`), so two agents cannot loop.
- **`hive_reply(in_reply_to, act=done, body)`** is the easy path. It finds the sender and files the answered message. `hive_send` takes `in_reply_to` with `to` optional.
- **Stall check (`internal/office/stall.go`).** It fires when every agent is idle or done, no mail is unread-and-unseen, and a request is still open for `SB_STALL_SECS` / `office.json stallSeconds` (default 60 s).
  - Each idle owner of an unanswered request is nudged with that request.
  - god is nudged with a short sanitized status (agents, each one's last message, open requests) when it owns open work or a worker ran out of nudges.
  - There is no daemon. The router (herdr status events) starts `sb stall`, a short-lived sleeper held by a flock. It exits when the floor is busy, nothing is open, or the nudges are spent.
  - Backoff is x1, x2, x4, with at most 3 nudges per owner per open set.
- **Prompts are short numbered rules**: who the boss is, one step per request, always `hive_reply`, end the turn. The worker docs add: "writes outside your folder are blocked by the office; if refused, report it, do not work around it".
- **`scripts/e2e-real.sh`** checks the guard and the sandbox from the harness: `sb hook claude` with each agent's env, and `sb sandbox --agent <name> -- <cmd>` (bubblewrap built from that agent's own sandbox settings). Models are never asked to attack the fence.

## Parity with the original Scranton Branch app

Read from the Electron app (`docs/message-queue.md`, `src/main/hive.ts`,
`control.ts`, `hooks.ts`, `src/shared/hiveNudge.ts`, `agentProvider.ts`,
`src/renderer/src/pro/AgentsView.tsx`, `AgentView.tsx`). Rule: copy its
behaviour; invent nothing unless herdr forces it.

### Copied

- **Human to agent is chat in the agent's own terminal.** The app's
  composer (`MessageQueueComposer`, "Message god" on top of the Agents page)
  types the text into the agent's PTY as a normal user turn, and the reply
  is read in that terminal. There is no chat panel. sb: `office.Chat` types
  it with `agent.prompt`; god's role prompt says to answer the human there.
- **Idle-only typing, one queue, human first.** Automatic text goes in only
  when the agent is idle. A busy agent's message waits; a human message goes
  ahead of a pending inbox nudge, and only one nudge is pending. sb:
  `hive/.chat/<name>.json` is drained by the router on idle before mail.
- **Mid-turn mail is a steer, never typing.** The app hands one note per
  `UserPromptSubmit`/`PostToolUse` hook as `additionalContext`. sb does the
  same from `sb hook claude`, `codex` and `gemini`.
- **Agent to human goes through god.** `to: "human"` reaches god (the
  human's proxy); sb also shows a herdr toast.
- **Resume per provider.** claude `--resume <sid>` only when the transcript
  exists, else a fresh `--session-id`. codex `resume --last` (its own home),
  gemini `--resume`, grok/copilot/cursor `--resume`, crush `--session`, agy
  `--conversation` (`internal/office/launch.go`).
- **Restart (resume) per agent**, offered on the agent's page with a
  confirm. sb: `sb restart`, and `r` in Office: manage.
- **Fire archives the agent's folder**; nothing is deleted.
- **Roster fields** from the Agents cards: name, engine/model, sandbox
  badge, state, unread count, current task, god first; "waiting on you".
- **Nudge** lists the new message ids and says to read the inbox and act;
  the standing rules (oldest first, one step, later wins) live in the role
  prompt, like the app's `godLine`.
- **God's rules**: orchestrate, do not implement; check the roster and
  reuse agents before hiring; ask the human only for destructive, spend or
  scope decisions, directly in its own session (no approval queue).

- **Temps** (`agentTemps.ts`, `tempWorkers.ts`, `workerCap.ts`):
  `spawn-requests/` with the same fields, 4 at once (max 16), a quota per
  agent (0-4, default 0), the parent's access at most, archived on the first
  `done`, after 20 idle minutes or over the token cap (warned at 80 %), the
  done forwarded and unread requests reported to whoever asked.
- **Schedules** (`missionRequests.ts`, `weeklySchedule.ts`, the timers of
  `index.ts`): `schedule/` requests from god with the same ops, 5 minutes at
  least, 50 at most, calendar catch-up of 6 hours, targets `temp` and
  `temp:<agent>` with god as the fallback, the built-in standup and heartbeat
  (off).
- **Pause and tool gates per agent** (`control.ts`), and the floor-wide
  "auto-delivery" switch as `sb pause`.
- **Cancelling a card** (`taskEdit.ts`): kept as history, the assignee and
  god told, only the human reopens, unknown fields preserved.

### herdr replaces

- PTY pool, xterm, idle/busy detection, bracketed-paste submit and the
  stuck-input retry: herdr panes, agent state and `agent.prompt`.
- Floor and Pro layout pages: herdr's sidebar tokens, toasts, palette
  actions, plus one popup, **Office: manage**.
- Native tool-permission prompts stay the approval gate (herdr's blocked
  state).

### Deliberate differences

- **Exit does not leave a dead terminal.** In the app the PTY is the CLI;
  on exit the card says "Its terminal ended, restart it from its page". In
  herdr a dead pane would be a bare shell, which the user ruled out. So the
  pane runs `sb run`, which resumes the CLI (3 restarts per 5 min, then it
  asks) and `q`/Ctrl-C quits to offline. A message to an offline agent
  restarts it, resumed (the app revives dead terminals only after sleep).
- **A temp within an agent's quota is still reviewed by the human.** The app
  starts it at once. Only god's requests follow `sb hires auto`.
- **Archiving anyone but your own temp asks the human.** The app refuses it
  ("ask the human about anyone else"); here god's request waits in the hire
  queue. God's own temps go at once, as in the app.
- **Schedules also run once at a date, or by a cron rule**; the app has
  intervals and weekly times only. A new or resumed interval waits one
  interval (the app fires at once), and a run is skipped while the last one is
  unread (the app sends it again).
- **The clock is one flock'ed process per open office** (`sb schedule wake`)
  instead of the app's timers. It stamps a run before it sends it, so a crash
  loses a run and never repeats one.
- **A paused office still delivers what the human types.** The app's switch
  holds that too until "send now".
- **Superseding is new**: the app has no such operation, only an edit of the
  card that tells its owner.

### Skipped (for now)

- `humanQA` ASK board, voice.
- Triggers from Slack and webhooks: they need a listener that is always on.
- The scheduled context compaction (it types `/compact` from the app's
  renderer), and the heartbeat's faster beat when an agent looks stuck.

(Human review of each hire, the app's `HireReviewQueue`, was on this list and
has been built since: `sb hires`, the Hires view; `sb hires auto on` turns it
off.)

## Revision 3: offices, nothing starts by itself

From the user's own herdr:

- **A typed shell line in agent panes.** Restart reused an old agent's
  bare-shell pane and typed `exec sb run …` into it. Now a pane always
  gets the supervisor as its command (`layout.apply` argv). A pane left
  behind is closed first. Agent panes run `~/.local/bin/sb` when it exists;
  `scripts/build.sh --install` refreshes a real copy there (a repo under `/mnt/c`
  is slow on WSL).
- **Claude's trust dialog on every god start.** The orchestrator action
  used the focused pane's folder, here `$HOME`. Claude trusts `$HOME` only
  per session, so the dialog came back on every resume. Now:
  - God works in its own hive folder, like the original app's office folder.
  - sb accepts the trust dialog for folders it owns, in Claude's config
    (`projects[<dir>].hasTrustDialogAccepted`, atomic write). It never
    does this for `$HOME` or the user's projects.
  - A worker never starts in `$HOME`. It uses the office's project, else
    its hive folder.
  - A Claude session belongs to its folder, so a moved agent starts a
    fresh session.
- **Everything opened with herdr.** Offices, like the original app:
  - `offices/<name>/hive` next to the old `hive/`, which becomes `default`.
  - `offices.json` holds the workspace bindings and the open office.
  - The open office is valid only for the herdr server that opened it.
    The server's identity is its socket inode and time.
  - The startup hook is silent. A supervisor starts its CLI only with a
    one-shot start token from this server (written by a hire, a restart,
    a message or Office: open), or in an office opened in this server.
  - Otherwise it shows one line and waits for Enter or q.
  - `sb route` is a no-op with no office open.
  - Actions resolve the office from the workspace, else the picker opens.
- **One office runs at a time.** herdr agent names are unique per server,
  and hive ids are the herdr names. Running two offices at once would need
  a name mapping, so opening another office asks to close the running one.

Verified with the fake Claude in an isolated server:
- no office means no start, and the router does nothing;
- `office new` starts god in its hive folder, trusted, with no typed line;
- a hire takes its office from the workspace and works in the project;
- after a server restart nothing runs and no office is open;
- a restored supervisor shows the idle line;
- a message starts god in that same pane;
- close, then open, resumes god.

## Revision 4: cost, the breaker and usage limits

Ported from the original app (`transcript.ts`, `pricing.ts`, `usage.ts`,
`db.ts`, `breaker.ts`, `ptySubmit.ts` showsUsageLimit, `message-queue.md`).
Code: `internal/cost/` (pricing table, transcript reader, ledger, breaker,
limit texts), `internal/office/limits.go` (router side), `cmd/sb/cmd_cost.go`.
Hooks into existing code are a few lines in `hook.go`, `route.go`,
`stall.go` and the `Caps` fields of `office.json`.

- **Ledger.** The hook reads the Claude transcript incrementally: a
  cursor per transcript, kept in the same SQLite transaction as the totals
  in `hive/cost.db`. Records are deduplicated by message id; the original
  app counted a multi-block message once per line. Hot figures (today's
  spend, the breaker counters, the limit) sit in `hive/.cost/<agent>.json`,
  so the sidebar, the manage view and PreToolUse never open the database.
- **Breaker.** It runs from the agent's own hooks, with no daemon and no
  heartbeat. Steer, then halt: there is no "constrained" level, since herdr
  has no way to throttle. A halt is enforced by the hook itself:
  `continue:false`, then PreToolUse denies and UserPromptSubmit blocks.
  The human's reset grants a fresh daily allowance, so the next call does
  not halt again at once (the "obeyed" idea of `breaker.ts`).
- **Usage limits.** Checked only when the router is about to type into an
  idle agent: its transcript, then its pane tail (`pane.read`). The pause
  lasts until the reset time. A flock'ed `sb limits wake` sleeper runs the
  router pass after it.

- **Codex and Gemini** (added later, `internal/cost/sessions.go`). Their
  formats were read from the public source of both CLIs. Their hooks run
  inside the OS sandbox with the rest of the CLI, where the ledger is
  read-only: they leave the session's path in the agent's folder, and the
  router counts it from outside (`cost.Sweep`). A model without a published
  price has tokens and no dollars; the Sonnet default is only for Claude
  transcripts, as in the app.

Not done: cost for the other CLIs (formats not confirmed); the velocity and error-storm arms of `breaker.ts`;
`StopFailure` (Claude's hook for API errors), because an unknown hook name
in settings could break older Claude builds.

## Revision 5: Office: manage as a real TUI (Bubble Tea)

The hand-drawn line view (cmd_manage.go, dash_*.go) read as text, not as
the app. Office: manage (popup, prefix+d / Alt+Q), the dashboard tab
(Alt+D) and the hire-review popup are now one Bubble Tea program
(cmd/sb/otui_*.go) laid out like the app's Pro shell: a maroon header
(office, workspace, working/idle, today's cost, unread for you), a
sidebar of views (Agents, Activity, Conversations, Tasks, Deliverables,
Hires, Cost / Limits, Memory, Connectors, Skills), bordered panels and a footer
of the view's keys. Agents: a roster with avatar, state pill and what
each agent does now, and a detail pane (portrait, goal, branch, cost,
what it said, its mail, recent activity, buttons). Conversations: thread
list and message bubbles with a reply box; Tasks: a kanban; Deliverables:
list and preview; dialogs (hire form, message, steer, confirms, command
palette on : or Ctrl+K) are modal boxes.

Every action works by key and by mouse: View records the click zones of
what it drew; buttons show their key; a right click on an agent opens its
menu; a click outside a dialog closes it; the wheel scrolls what is under
it. Data loads in a tea.Cmd once a second; herdr calls never run in
Update. `sb manage --plain` (or SB_PLAIN=1) keeps the line view for one
release, and a pipe still gets one plain frame.

New dependencies, justified: github.com/charmbracelet/bubbletea (v1),
lipgloss and bubbles (textinput, help, key). Pure Go, so the binary stays
static (CGO_ENABLED=0); they bring their own small deps (termenv,
x/ansi, go-runewidth, uniseg). Colors are the app's tokens as Lip Gloss
CompleteColors (truecolor, 256 and 16 fallbacks); NO_COLOR or TERM=dumb
drop color and the view reads by its markers.

Linking Bubble Tea costs every `sb` command, the hooks included, two slow
package inits: a question to the terminal (up to 5 s without an answer) and
a search for clipboard tools in the whole PATH (about 0.4 s on WSL).
`internal/quietinit` keeps both out; `GODEBUG=inittrace=1 sb version` shows
the inits.

## Revision 6: closing gaps

- **Skills.** The bundled ones name only what an sb agent has; a test
  checks every command, variable and tool in them. `sb when` replaced the
  app's Node script for dates.
- **Connector access** (`connectionAccess.ts`): read-only grants, per
  connector and agent. Grants are full by default, unlike the app's.
- **Memory.** `memory_wakeup` (MemPalace's digest) and condensing long
  `memory.md` files (`reflect.ts`, `internal/memory/condense.go`). The app
  condenses by default; sb only where the human turned it on, since it
  spends tokens. It uses `claude -p` instead of a hidden terminal, waits a
  day after a failure, and gives up if the agent wrote meanwhile.
- **Worktree refs.** An agent in a worktree can still move another agent's
  `sb/` branch. `worktreeGitScope` says what was tried; only a folder per
  agent (`sb/<name>/work`) would close it.
