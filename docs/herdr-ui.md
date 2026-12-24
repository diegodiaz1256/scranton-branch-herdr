[← Documentation](README.md)

# Manage it from herdr's UI

Everything is a plugin action, so it shows up in herdr's command palette
(titles start with "Office:") and can be bound to keys. Actions that need
input open a small popup that asks one thing and closes. The roster also
lives in herdr's sidebar, and one view gathers everything: **Office: manage**.

| Action (`scranton-branch.<id>`) | Context | What it does |
|---|---|---|
| `open` | workspace, pane | Pick an office or make a new one (see Offices) |
| `close` | workspace, pane | Confirm, then stops the office's agents (data stays) |
| `manage` | workspace, pane | The Office view (below), as a popup |
| `dashboard` | workspace, pane | The same view live in a tab of its own (stays open) |
| `orchestrator` | workspace | Starts or resumes the office's god in the office's workspace; a toast if it already runs |
| `hire` | workspace | Popup: name, engine, role, goal, folder |
| `message-god` | workspace, selection | Popup with a text box for god; with a selection, sends it as is |
| `message-agent` | pane, selection | Same, to the agent in the focused pane |
| `inbox` | pane, workspace | Unread mail of the focused agent; on any other pane, Conversations at your next unread message |
| `halt` | pane | Halts the focused agent (its turn ends, it stays up); on a halted one, unhalts it |
| `steer` | pane | Popup with a text box: a note for the focused agent mid-turn (idle: its next prompt) |
| `fire` | pane | Confirm, then closes the agent's pane and moves its folder to `hive/archive/` |
| `status` | workspace | The Office view on Agents |
| `memory` | workspace | The Office view on Memory: search, or `n` to remember something |
| `connectors` | workspace | The Office view on Connectors |
| `stop-all` | workspace | Confirm, then closes every agent's pane (folders and mail stay) |
| `review-hires` | workspace | Opens Office: manage on the pending hire requests |
| `schedules` | workspace, pane | Opens Office: manage on the schedules |
| `pause` | workspace, pane | Pauses the office; again: resumes it |
| `restart`, `restart-force` | pane | Restarts the focused agent, its session resumed (as `sb restart`); `restart` refuses mid-turn |
| `approval-allow`, `approval-deny` | workspace, pane | Answers the oldest permission request: the focused agent's first, else the office's |
| `hire-approve`, `hire-reject` | workspace, pane, selection | Decides the hire request named in the selection, else the oldest |
| `office-open` | selection | Goes to the office named in the selection, opening it first if it is closed |

These last four take what they act on from the context, never from a popup,
so a client of herdr's socket runs them with `plugin.action.invoke`, e.g.
`{"plugin_id":"scranton-branch","action_id":"office-open","context":{"selected_text":"acme"}}`
or `"action_id":"restart","context":{"focused_pane_id":"w1:p3"}`. Results and
errors go to a toast and to the action's log (`herdr plugin log list`).

## Tokens for clients

sb keeps the office's state in herdr's metadata, so a client of herdr's
socket (a Stream Deck plugin, a status bar) reads it with `workspace.get`
and `agent.list` and hears of each change through the `workspace.metadata_updated`
and `pane.updated` events: no sb process, no polling. The router refreshes
them on every pass (any agent state change), and on office open and close.
Names and formats stay: tokens are added, never renamed. All values are
strings.

herdr cuts a value at 80 characters, so the two long ones (`sb_offices`,
`sb_avatar`) go on in `<name>_2`, `<name>_3`…: join them in order until one
is missing.

On the office's workspace:

| Token | Value |
|---|---|
| `sb_office` | the office's name |
| `sb_office_state` | `open`, `closing` (a closing time waits for ACKs), `paused`, `closed` |
| `sb_asks` | permission requests waiting for you |
| `sb_hires` | hire requests waiting for you |
| `sb_approvals` | both together |
| `sb_agents`, `sb_live`, `sb_working`, `sb_blocked` | members; running; working; blocked |
| `sb_human_unread` | your unread hive mail |
| `sb_waiting` | what waits for you in every open office: `⚑ 2 approvals, oldest 12 min`; not set while nothing waits |
| `sb_offices` | every office of the session, JSON: `[{"name","open","workspace","agents"}]`, the open ones first; in parts (above). Past 960 characters the offices used longest ago are left out: `sb office list --json` has them all |

On each running agent's pane (besides the sidebar's `sb_role`, `sb_line`,
`sb_unread`, `sb_order`, `sb_cost`, `sb_sandbox`…):

| Token | Value |
|---|---|
| `sb_office` | the office it belongs to |
| `sb_name` | its sb name, what sb commands take (herdr's is `<office>_<name>`) |
| `sb_engine` | claude, codex, gemini, opencode, pi… |
| `sb_state` | `crashed`, `approval`, `HALTED`, `paused`, else herdr's (`idle`, `working`, `blocked`, `done`, `starting`) |
| `sb_asking` | its permission requests waiting for you |
| `sb_reason` | why it does not move: `waiting for tests`, `waiting for you`, `waiting for <agent>`, `usage limit until 15:00`…; not set when it works or has nothing to wait for |
| `sb_icon` | its avatar glyph (Nerd Font, or ASCII with `SB_ICONS=ascii`) |
| `sb_avatar_color` | its name color, `#rrggbb` |
| `sb_avatar` | its 14x14 portrait: `14x14;#c0,#c1,…;` then one key per pixel, row by row, the key being the palette index in `0-9a-zA-Z` (`.` transparent); in parts (above) |

## Office: manage (and Office: dashboard)

One full-screen TUI (Bubble Tea) for the focused workspace's office (if
there is none it says how to create, open or import one), laid out like the app: a header (office,
workspace, agents working / idle / halted, today's cost, your unread
mail), a sidebar of views, bordered panels and the view's keys in the
footer. `Office: manage` (prefix+d, Alt+Q) opens it as a popup;
`Office: dashboard` (Alt+D) as a herdr tab of its own (live; Enter focuses
an agent and the tab stays open). When an agent files a hire request the
same program opens on Hires and closes once every request is decided.
The small popups (message, steer, hire, fire, offices, launcher, shortcuts)
are single dialogs of the same program: what fails goes back to the dialog
with what you typed, and what works ends in a herdr toast.

Everything works by key **and** by mouse: click the sidebar, a row, a
card, a button (each shows its key, e.g. `h Halt`); right-click an agent
for its menu; the wheel scrolls what is under it; a click outside a
dialog closes it (not when it would lose what you typed). `:` or Ctrl+K opens a command palette with every action
(type to filter), `?` the full key list.

| View (1-9, 0, S, V, Tab) | Shows | Keys |

| View (1-9, 0, S, C, Tab) | Shows | Keys |
|---|---|---|
| 1 Agents | roster: avatar, name (★ god), role, engine, state pill (`working`, `idle`, `blocked`, `approval` (a permission request waits for you), `HALTED` by you, `breaker`, `limited`, `crashed` (its CLI keeps exiting), `offline`), what it does now (`▸ Bash go test · 2m13s`), cost today, unread; the selected agent's detail: portrait, goal, worktree branch, sandbox, cost, what it said, its last mail each way, recent activity, buttons. `v` swaps the list for a diagram of the office: a box per agent (name, state, task, open tasks) in rows, you on top when you wrote, then the orchestrator, its agents, and temps under whoever hired them; an edge for the mail between two of them, drawn in steps with rounded corners (one trunk from a box to all it writes to), with `▼n`/`▲n` by each box for the mail into it; a long office scrolls. Beside it, the selected agent's open tasks (the orchestrator's include the ones nobody has) and its mail: drag a task onto another agent's box, or press `T`, to hand it over (the old owner is told to stop, the orchestrator to dispatch it) | Enter focus its pane · m message · t steer mid-turn · h halt/unhalt · r restart (resumed) · i inbox · f fire · v graph (arrows move to the nearest box that way, or a click; T hand over a task; the wheel scrolls; Esc back) |
| 2 Activity | every agent's turns, tool calls, refusals and mail, newest first | Enter focus that agent · m message it |
| 3 Conversations | hive mail threads (waiting / answered / note, ● unread by you) and the selected thread as message bubbles, with a reply box. Opening one marks it read | Enter read · r reply as you · n new (to an agent or everyone) · u next unread · M mark all read · ← back |
| 4 Tasks | `tasks.json` as a board: To do, Doing, Blocked, Done (one column at a time in a narrow window). A card that waits for your answer says so | ←→ column · ↑↓ card · Enter open · n new · e edit · w assign · `<` `>` or drag move · t move to a status · d cancel · R replace · r answer its question · / search title, who, status · f filter by status · Esc clears |
| 5 Deliverables | files under `research/`, a group per topic folder (its main document first), with a preview: Markdown and HTML as formatted text, images as pixels. See "Reading deliverables" below | → focus the preview: ↑↓ PgUp PgDn scroll (the line cursor goes along) · space marks a range · c comments the lines · R sends all comments on the file to its author as one message (the file path, the lines and the quoted text; for rendered Markdown or HTML it says the line numbers are matched back to the source) · A ask its author about the file (chat opens with the path cited; the author is the agent whose folder it is in, else the orchestrator) · Enter open the way you chose for its type (none: a split beside; `.html`, `.pdf`, images with the desktop app) · w open with… · z full screen · r source or formatted · T contents · t status · D what changed · * pin · . show the working files · Enter ← → on a folder close or open it · o desktop app · d folder · / search the path and the text of text files (first MiB; ¶ marks a text-only match, the preview jumps to the first matching line) · f filter by type · F by folder (an agent's, or research) · v order (topics, newest, name, size) · Esc clears · H git history of the file (when its folder is in a git repository): commits with date, author and message, ↑↓ Enter shows that version in the preview |
| 6 Hires | **Approvals** on top: the workers' permission requests waiting for you (oldest first; the same requests the worker's pane, and with `approvals orchestrator` the orchestrator's `human_permission` dialog, ask: the first answer wins), then the waiting hire requests. The badge counts both; the Agents view shows a `⚑ N approval(s) waiting` line and the agent's pill reads `approval` | l allow the oldest once · L always allow (the rules Claude Code suggested, for that agent's session) · d deny (with a note for the agent) · v the whole request · y approve · n reject (reason) · e edit role, engine, folder, worktree · Y approve all |
| 7 Cost / Limits | the plans' 5-hour and weekly usage windows; spend today and in total per agent, breaker and limit state | Enter go to the agent · h halt |
| 8 Memory | the shared memory with a search box. With the box empty it opens on **Top**: the concepts the office knows most about (names that recur across agents' `memory.md`, what they remembered and `research/`) and the memories that tie the most of them together, pinned ones first. **Map** is the same knowledge as a graph: concepts linked when they share a note (braille lines), agents (◆) and documents (▪) beside what they mention, the picked concept's links and who knows it in a card. With a concept picked, only its links and the strong ties between other concepts are drawn, and lines stop short of the words. **Newest** is the newest remembered items. A search lists its results; each shows its day, agent and source (a remembered item or the file it came from), and a badge says `[semantic]` (MemPalace) or `[keyword]` (full text, with why); on the map the concepts it names turn green | / search · Enter read · v Top / Map / Newest · on the map ←→↑↓ pick a concept (or click it), Enter its notes and related concepts · n remember something |
| 9 Connectors | installed connectors with their state (ready, needs secret, reachable, failing) and grants, the selected one's details (secrets masked); v switches to the preset catalog | n add · e edit · g grants · t test · d remove · Enter details · v catalog |
| 0 Skills | office and bundled skills, who gets each, the selected SKILL.md | n add · e agents · d remove · Enter read |
| S Schedules | what runs when: next run, rule, who gets it; the selected one in full, and the temps at work. `v` switches to the Triggers section: each trigger, its last result, the history | n new · e edit · p pause/resume · r run now · d remove · Enter details · v triggers (there: n new · p on/off · t test · d remove) |
| V Secrets | the vault in four sections (v or ←→ switch, / searches each): **Secrets** (state `set` / `NO VALUE` / reference, who may use it, the runners that use it; never a value), **Runners** (on/off, usable or why not, approval, secrets, last run), **Requests** (runs and proposals waiting for you, with what changed since your last yes, then the vault's history from the office log) and **Grants** (what you approved, per agent and runner, current or stale). The badge counts what waits for you, else secrets with no value | Secrets: n add · e edit (name, note, agents) · r new value · w who (tick agents) · t test (resolves? how long; never the value) · u used by · y copy the name · R rename · D copy to another office · I import a .env · d remove. Runners: n add · e edit · r run now · A run as an agent · p switch off/on · m approval · s secrets (tick them) · h history · R rename · C duplicate · d remove. Requests: y approve (a proposal: review and add) · a always · n decline · e edit a proposal and add it. Grants: d revoke · D all of the agent · r all for the runner. Anywhere: L lock every runner · X export the metadata · F the secret folder |

| S Schedules | what runs when: next run, rule, who gets it; the selected one in full, and the temps at work | n new · e edit · p pause/resume · r run now · d remove · Enter details |
| C Changes | every repository of the office: the branch of each checkout and who works there, the agents' worktrees, branches pushed; commits ahead/behind, lines, files, uncommitted, to push, the PR or MR (CI, approvals, open threads, what blocks it), god's merge request, conflicts, turn checkpoints; who is not listed and why; then a file list and a colored diff, side by side when wide. `v` shows each repository's branches as a tree instead, with who is on which | Enter files / diff · v list / branch tree · in a diff ↑↓ space mark · c comment · R send the review · s split · n N file · m merge · p open PR/MR · o PR/MR in the browser · r refresh · t test · X decline · u setup · K checkpoints |

In any message box (new conversation, message to an agent), typing `@` opens a picker of deliverables: ↑↓ choose, Enter writes the full path (an agent can open it), Esc closes the picker and keeps the `@`.

Everywhere: `a` hire (a form: name, role, goal, engine, folder with `~`,
own worktree), `o` start the orchestrator, `O` offices (open, create, close,
export, import), `i` your next unread message, `N` new conversation, `s`
memory, `c` connectors, `V` secrets, `P` pause / resume the office, `x` stop every agent (confirm), `q` / Esc close
(Esc does not close the dashboard tab). In a text box Enter sends and Ctrl+J
breaks the line.

A change to a task card is written to `tasks.json` as it is on disk at that
moment (only that card, whole or not at all), and the agents it concerns and
the orchestrator are told by hive mail.

### Reading deliverables

**Open with.** `w` lists the ways to open the selected file: the preview, the
full screen, a split to the right or below, a new tab, a web browser, an editor
(`SB_EDITOR`, else VS Code), the desktop's app. `a` (Always) keeps the choice
for the file's type. Enter and a Ctrl+clicked deliverable link use it from then
on; `x` in the menu forgets it. The choices are yours, for every office:
`open-with.json` in sb's state folder. The browser is `$BROWSER`, else the
first one found; it shows a Markdown file as plain text.

**The reader.** Full screen, a split and a tab show the same view as the
preview: formatted Markdown and HTML, links, line comments, history. `/` finds
text in the document (`n` and `N` go to the next and previous match), `T` lists
its headings, and a long document has its contents beside it when the window is
110 columns or wider. `r` switches between the formatted text and the source
and stays at the same place, in the preview too. `q` closes it. In a pane of
its own, it asks first when comments were not sent. `sb view FILE` opens it
from a shell for an office's file; other files, folders and text over 1 MiB go
to `$PAGER` (`sb view --pager` always does).

**The list.** Each topic folder is a group that Enter, ← and → open and close.
Its main document comes first: a README, index or main file, one named like
the folder, a report or a summary, else the newest document. `*` pins a file on
top. Working files (data such as JSON and YAML, logs, scripts and source code)
are left out, and the title says how many: `.` shows them, and a search or a
filter always looks at every file.

**New and changed.** `●` marks a file made since you first looked at the list
and never opened, `~` one that changed since you last opened it. `D` shows what
changed, line by line (text files up to 512 KiB). What you opened, pinned and
marked is kept beside the office's connectors, where no agent can read it.

**What is known of a document.** The line under its path has its status, who
wrote it, its task card, ticket and merge request. `t` sets the status: draft,
needs review, approved or outdated, and can tell the author. An approved
document that changes goes back to "needs review". A document can say these
things itself, in a Markdown file's front matter or an HTML page's `<meta
name="status" content="draft">`; your status wins:

```markdown
---
status: needs review
author: jim
task: T-12
ticket: ABC-34
mr: https://git.example.com/team/app/-/merge_requests/7
---
```

Without them, the author is the agent whose folder it is in or who has the
task; the task is the card whose deliverable is that file or folder; the
ticket is a key such as `ABC-34` in the folder's name; the merge request is the
first one the document links to.

**Deliverable links.** Agents print each file they hand you as
`http://sb.localhost/<office>/research/...` (or `.../agents/<id>/...`), the
path from the office's hive. `sb://<office>/...` links are understood too; in
WSL, `sb links install` registers `sb://` with Windows for your user (no
administrator), so one pasted in Win+R or a browser opens the office. Ctrl+click it in the agent's pane and this view
opens on Deliverables with that file selected and previewed, or the way you
chose for its type (Open with, above). herdr makes
OSC 8 hyperlinks and plain `http(s)://` URLs Ctrl+clickable, and sends a
click whose URL matches a plugin's `[[link_handlers]]` pattern to that
plugin: sb's (`herdr-plugin.toml`) takes `sb.localhost`, `sb://` and
`file://` links. A `file://` link into an office works the same way; a file
outside one opens in the desktop app (pictures, PDF, HTML) or the viewer
pane (anything else; nothing is run). Other links open as before (http(s)
in the browser). Without a click: select a path and run *Office: open a
deliverable link* from the command palette, or `sb open <link|path>` in a
shell. Needs herdr's `ui.mouse_capture = true` (the default) and the plugin
linked again after updating (`herdr plugin link "$PWD"`); agents started
before get the link instructions when restarted. Windows Terminal: set
`"experimental.detectURLs": false` in its `settings.json`, or it opens the
link in the browser before herdr sees the click. A file outside the
Deliverables list (an agent's `.md`, deeper than three folders) opens in the
viewer pane instead.

**Links between deliverables.** In the Deliverables preview, the links of a
Markdown file are hyperlinks (OSC 8): relative ones (`./review.md`,
`../sprint/plan.md`) are read from the file's own folder, `research/...`
from the office's hive, and `http://sb.localhost/...` as they are. A file
name in backticks (`` `deferred.md` ``) that names a file next to it or in
`research/` is a link too. A click on one opens that file in the same
preview; Backspace goes back to the file you came from (the last 50). A
Ctrl+click goes to herdr as any link; web links keep their address after
the text and open in the browser. Agents are told to cite other files as
Markdown links inside what they write, and `sb links fix [--dry-run]
FILE.md` turns the names in backticks of an older file into relative links
(fenced code and names that are not files stay as they are).

Colors are the app's tokens (maroon, gold, the status colors) with 256-
and 16-color fallbacks; `NO_COLOR=1` turns color off and the view reads
by its markers. `sb manage --plain` (or `SB_PLAIN=1`) keeps the previous
line view for one release; piped, `sb manage` prints one plain frame.

The activity comes from each agent's hook: `sb hook` appends one line per
prompt, tool call, refusal and stop to `agents/<name>/activity.jsonl` in
the agent's own folder (bounded: about 200 lines). The dashboard reads only
small files every second (the tails of those feeds and of `log.jsonl`, the
mail folders with each message parsed once, `tasks.json`, a shallow walk of
`research/`). While it runs it also sets a `$sb_doing` sidebar token on
each working agent (its current tool and target).

`log.jsonl` is bounded: past 8 MB the writer rotates it to `log.1.jsonl`
(three old files are kept: `log.1` newest to `log.3`) and the new file starts
with a checkpoint of the open requests, so the router and the stall check
read only the current file, and a long-running dashboard reads only the
bytes added since its last tick. The views that show recent mail reach into
`log.1.jsonl` right after a rotation.

Messages from you (`m`, the message actions, `sb send`) are one chat turn.
A message with several lines, or longer than 4000 characters, is written
whole (lines kept, control characters removed) to
`agents/<name>/inbox/attachments/human-<time>.md` in the agent's own folder,
which it can read inside its sandbox, and the turn typed into its pane says
how long it is, its first line and `read <that file>`. Those files are
dropped after 30 days. A short one-line message is typed as is. In every popup Esc cancels at once; folders accept `~` and paths
relative to the focused pane's folder.

## Agent panes never drop to a shell

Each agent pane runs `sb run <name>`, a small supervisor. If the CLI exits
(`/exit`, Ctrl-D, a crash) it starts it again resuming the same session
(Claude: `--resume <id>`), at most 3 times in 5 minutes before it asks.
While it asks, the agent is `crashed`: a toast says so, the dashboard's pill
and the herdr sidebar line (`✖ crashed`) show it, and Enter in its pane, `r`
in the dashboard, `sb restart` or a message to it starts it again (and
clears the mark).
Press `q` or Ctrl-C during the 2-second pause to really quit: the agent goes
offline, and a message to it (or `r` in the manage view, or `sb restart`)
brings it back, resumed. You talk to an agent in its own pane; hive mail is
only for agent-to-agent work.

What herdr shows natively:

- Sidebar tokens on each agent's pane: `$sb_role`, `$sb_mail` (what
  needs it by state: `✉ 1 new, 1 in progress`), `$sb_inbox` (only the count, `✉2`), `$sb_task` (its oldest unanswered request), `$sb_sandbox`,
  `$sb_cost` (its spend today) and `$sb_limit` (`halted`, or
  `limited→15:00`), and `$sb_doing` (what it is doing now, set while the
  dashboard runs). The plugin's agent view groups them by office (see Sidebar order).
- Toasts: mail written to `human` or flagged `needs_human` (it also lands in
  `hive/human/inbox`, read with the `inbox` action or `sb inbox human`), a
  stalled office, a worker's permission request (answer it in the dashboard's
  Hires view or in the worker's pane) and a crash loop.
- The sidebar line says `⚑ waits for your approval` on a worker with a
  permission request, `⚑ N approval(s) waiting` on the orchestrator, and
  `✖ crashed` on an agent whose CLI keeps exiting.
- What waits for you, always in sight (see Approvals and notices).
- herdr's own agent states (idle, working, blocked, done) and notifications.

## Approvals and notices

Permission prompts, git, SSH and Docker questions, runs, hire requests and
agents that keep crashing wait for you in one list, whatever office they
come from.

**In sight from anywhere.** While something waits, the right end of herdr's
tab bar says `🔴 2 approvals, oldest 12 min`, each workspace in the sidebar
has the same line in red, and so does the header of the dashboard. `sb keys
install` writes the first two into herdr's config (run it again after an
update); if you have a `tab_bar_right` or a `[ui.sidebar.spaces]` of your
own, it leaves them alone and prints what to add. A narrow tab bar gives way
to the tabs: the sidebar still shows it.

**One popup.** Alt+Y (Office: approvals; `!` in the dashboard) lists them
all, the oldest first, with the agent, its office, the command, its reason
when it gave one, and how long it has waited: `l` allow, `a` always, `d`
deny (with a note), `v` the whole request, `g` go to the agent. In a shell:
`sb waiting` (`--json` for scripts).

**While you were away.** `W` in the dashboard (Office: what happened while I
was away, `sb away`) lists it by what needs you first: decisions, blocked,
finished, pushes and merges, team and cost.

**Until you answer.** An approval is told again after 2, 5 and 15 minutes,
then every 15; several that are due share one notice.

```sh
sb notify                    # what is set
sb notify remind 1,5,10      # or off
sb notify desktop on         # also a Windows toast (WSL), notify-send or macOS notification
sb notify dnd 45m            # do not disturb: on, off, 45m, 18:00
sb notify set mail off       # a kind's level
sb notify test               # one of each, and what went wrong
```

| Level | What you get | Default for |
|---|---|---|
| insist | sound, desktop, again until answered | `approval`, `crash` |
| notify | a toast with a sound, once | `limit` (usage limits, the breaker, a stalled office) |
| quiet | a toast without a sound | `mail`, `done` |
| off | nothing | |

Do not disturb silences all of it; the indicator stays, and what is due is
told when it ends. The choice is yours, for every office (`notify.json` in
sb's state folder). herdr's own toasts are off until its config says
`[ui.toast] delivery = "herdr"`; `sb doctor` checks it. With `delivery =
"system"` herdr already sends desktop notifications: leave `sb notify
desktop` off then.

## New, seen, in progress

`sb status`, the sidebar's `$sb_mail` and the agent's card in the dashboard
tell the messages in an agent's inbox apart:

| State | Meaning |
|---|---|
| new | not shown to it yet; the office wakes it, or shows it at its next step |
| seen | a request shown to it (mid-turn, by a wake, or it read its inbox) and not answered |
| in progress | it called `hive_start`, or answered without closing the request; `sb status` also shows what it waits for |
| notice | shown to it, and needs no answer (`inform`, `done`, `refuse`, `agree`) |

The count (`$sb_inbox`, the badges, `unread` in `sb status --json`) is what
needs the agent: new messages and unanswered requests. Notices are not in it;
`sb status` and the agent's card show them apart (`1 seen; 2 notices`).

A `request`, `query` or `propose` stays open until it is answered. A notice
leaves the inbox by itself once the agent read it in full with `hive_inbox`
and that turn ended well (engines without hooks: once herdr shows them idle);
one it only saw announced stays. A very long inbox is taken as read up to
about 24 KB per call, as a CLI may cut the rest.

The text that wakes an agent lists only what is new:
`[hive mail] 1 new, 2 in progress, 8 read. New, oldest first: …`. After a
failed turn or a restart, with nothing new, it lists again what is still open.

When an agent's turn ends with a request seen
but neither started nor answered, the office reminds it once, a minute later
(`stallSeconds` in the hive's `office.json`), whatever the others do. It does not while the
agent waits for one that works, has a background job running (Claude Code
only: the other CLIs do not report theirs) or said in `hive_start` what it
waits for; the last two count for an hour at most.

## Sidebar order

The "Office" sidebar view lists the agents grouped by office (by name), in
their Alt+1..9 order within each, so the numbers stay put when mail arrives.
While several offices are open, each agent's name ends in its office
(`1 god ★ · acme`). Agents of no office come last.

```sh
sb sidebar            # what is set
sb sidebar inbox      # in each office, the most open mail first (number: back to Alt+N)
sb sidebar current    # only the agents in the focused workspace (all: every office)
```

## Direct shortcuts (no prefix)

Like Omarchy's Super+key, but on Alt (the OS and Windows Terminal keep
Super; Alt+Space, Alt+Enter and Claude Code's Alt+P / Alt+T are left
alone). `sb keys install` writes them into `~/.config/herdr/config.toml`
as one marked block (`# >>> scranton-branch keys >>>` … `# <<<`), after a
timestamped backup (`config.toml.bak-YYYYMMDD-HHMMSS`), then runs `herdr
config check`, puts the backup back if it fails, and reloads the running
server (`herdr server reload-config`; a client attached with
`--remote-keybindings` needs a detach and reattach). New plugin actions
need no reload: herdr rereads the manifest. It also names the terminal
window after the office (`[ui] window_title = "🐐 {workspace}"`, in your
`[ui]` table if you have one, marked `# scranton-branch`), so a Stream
Deck profile or a window manager can tell herdr and the office apart; a
`window_title` of your own is left alone. `sb keys uninstall`
removes the block and that line, `sb keys` lists them, Alt+K shows them in herdr. Alt+1..9
goes to the agent with that number in the sidebar and the Agents view (the
orchestrator is 1, the rest by name). A stopped one is started, its session
resumed, if its office is open. They are left out when you have your own
`[keys.indexed]`. Past nine agents, Alt+J (*Office: go to an agent*) lists
them all: type any part of a name, its display name or its role (the filter
is fuzzy) and Enter goes there. Alt+N (*Office: next agent that needs you*)
goes to the most urgent one: a permission request or a question waiting for
you (the orchestrator when its approval dialog is open), then a crash loop,
then mail an agent wrote to you, then an idle agent with unread mail; a
toast says why. Pressed again from that agent's pane it goes on to the next.
Note that an Alt key bound here no longer reaches the
program in the pane (e.g. readline's Alt+D).

| Key | Does |
|---|---|
| Alt+d | office dashboard (live tab) |
| Alt+x | launcher: every office action, type to filter |
| Alt+> | quick actions on a US keyboard (Alt+Shift+.) |
| Alt+: | quick menu: everything, the focused agent's first; configurable (quick.json; Alt+Shift+. on a Spanish keyboard) |
| Alt+k | shortcuts cheatsheet |
| Alt+1..9 | go to agent 1..9 (the number in the sidebar; a stopped one starts, resumed) |
| Alt+j | go to any agent: type part of its name |
| Alt+n | go to the next agent that needs you (approval, question, crash, mail for you, idle with mail) |
| Alt+y | approvals: everything that waits for you, in every open office (allow, always, deny) |
| Alt+m | message the focused agent |
| Alt+g | message the orchestrator (god) |
| Alt+s | steer the focused agent mid-turn |
| Alt+h | halt / unhalt the focused agent |
| Alt+i | inbox (focused agent, or yours) |
| Alt+a | hire an agent |
| Alt+e | edit the focused agent (or pick one) |
| Alt+u | open / switch office |
| Alt+q | manage popup (same views as the dashboard) |

## The quick menu (Alt+: / Alt+>)

One menu for everything sb does. Type to filter (every word must match the
title, the section or the id; then loose matches), ↑↓ PgUp PgDn, Enter. It
is in sections:

- **Pinned** and **Recent**: your pins (quick.json), then the five items
  you use most (counted per user, in `quick-usage.json`; a use this week
  counts double).
- **Focused agent** (the agent of the pane you are in): message, send the
  selected text, steer, a new hive message, give it a task, schedule
  something for it; interrupt its turn (Esc in its pane), halt/unhalt,
  pause/resume its mail wakes, restart resumed, start fresh (a new
  session); model (the engine's list, or any name), effort, permissions
  (one step to each other mode, claude), sandbox off (typing its name) or
  back on, rename (the name shown), role/goal/instructions, engine (a new
  session), the whole edit form, connectors and skills, the secrets it
  gets; its inbox, tasks, deliverables and memory notes (the dashboard
  view narrowed to it), its cost and the caps, its screen now, its
  transcript (claude), its session id; a shell in its folder (a herdr
  split), its folder in the viewer, its folder path; its git worktree
  (make one, see commits ahead/behind and how to merge, remove it: the
  branch stays); move it up or down in the Alt order; fire it.
- **Agents**: go to, message or edit every other agent.
- **Office**: hire, orchestrator, message god, new conversation,
  broadcast, your mail, approve all hires, new task, new schedule,
  remember, search memory, add a connector, secrets and runners, house
  rules, settings, spending caps, pause/resume the office, every agent's
  screen, the dashboard, status, stop all, switch/create/rename/export/
  import/close office, apply the sb update, open a file or link, the Alt
  keys and `sb keys install`.
- **Views**: every dashboard view. **Custom**: yours. **This menu**:
  customize it, edit quick.json, show every id.

`sb quick list [--agent NAME]` prints every item's id; `sb quick edit`
opens the config in `$EDITOR` and checks it; `sb quick check`, `sb quick
path`. In the menu, *Customize this menu* pins, hides and renames items
without touching the file by hand.

The config is `quick.json` in sb's state folder
(`~/.local/state/scranton-branch-herdr/`, or `$SB_HOME`):

```json
{
  "pin": ["agent.model", "agent.message"],
  "hide": ["agent.fire", "office.import"],
  "rename": {"agent.restart": "Reboot {agent} (resumed)"},
  "recent": 5,
  "custom": [
    {"id": "review", "title": "Ask {agent} to review the selection",
     "prompt": "Review this and say what is wrong with it:\n\n{selection}"},
    {"id": "tests", "title": "Run the tests in its folder", "shell": "go test ./... 2>&1 | tail -n 40"},
    {"id": "my-tasks", "title": "Its tasks", "view": "tasks", "filter": "{agent}"},
    {"id": "update", "title": "Apply the sb update", "action": "apply-update", "section": "Mine"}
  ]
}
```

`hide` takes a prefix ending in `*` (`"office.*"`). A custom item has
exactly one of `prompt` (typed into the focused agent's session, or `to`'s;
with `{selection}` and nothing selected, the message form opens with it),
`shell` (runs in a new pane beside yours, in the focused agent's folder,
then leaves a shell there), `view` (a dashboard view; `"filter":
"{agent}"` narrows it to the focused agent) or `action` (a plugin action
id). Placeholders: `{agent}`, `{office}`, `{selection}` (the text selected
in herdr), `{cwd}`. In `shell`, they become `"$SB_SELECTION"` and the like,
and the values travel in the environment: a selection holding quotes,
`$(...)` or backticks is never run. A broken file is shown as the menu's
first item and ignored; it never stops the menu.

## Prefix keys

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

# Sidebar: its mail by state next to the name, role and current task below.
[ui.sidebar.agents]
rows = [["state_icon", "agent", "$sb_mail", "$sb_cost"], ["$sb_role", "$sb_limit", "$sb_task"]]
```

`stop-all` has no key on purpose: run it from the palette.
