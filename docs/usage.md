[← Documentation](README.md)

# Using sb: offices, agents, automation

## Use

Run these from a pane inside herdr, or set `HERDR_SESSION` or
`HERDR_SOCKET_PATH`.

```sh
sb office new acme --project ~/project   # an office (its own hive), god starts
sb hire jim --role "backend dev"         # works in the office's project
sb hire bob --role reviewer --cwd ~/other-repo
sb hire pam --kind codex --role tester   # any herdr agent kind
sb hire kim --worktree --role "feature X" # its own git worktree, branch sb/kim/work
sb steer jim "use postgres, not sqlite"  # a note mid-turn (before its mail)
sb halt jim                              # end its current turn; it stays up
sb unhalt jim                            # lift your halt (not the cost breaker's)
sb restart jim                           # restart it, resumed (idle or offline; --force mid-turn)
sb send god "Plan the auth refactor and split it between jim and pam"
sb status                                # roster, herdr state, inbox
sb memory search "how do we sign tokens"   # semantic with mempalace, else keywords
sb memory status                         # which mode, and why
sb connectors catalog                    # presets: GitHub, GitLab, Bitbucket, Linear, Slack, Notion, Sentry, Postgres, REST APIs…
sb connectors add github --preset github --agent jim   # asks for the token (or --set KEY=op://…)
sb office list | open <name> | close     # offices of this herdr session
sb office tabs [own|ask|close|keep]  # open offices apart (default) or in your workspace
sb office rename <old> <new> [--close]   # rename a closed office
sb merge kim --squash --test "go test ./..." # land a worktree branch (or --pr: gh)
sb fire jim [--remove-worktree [--force]] # close its pane, archive its folder
sb stop-all                              # stop every agent; data stays
```

**Editing an agent.** `Alt+e` in its pane, `e` in the Agents view, `E` from
any view, or `sb edit <name>` (`-h` lists the flags). Engine, model (a list per
engine, `sb models`; any other name works), effort, permissions (auto by
default; or asks, edits without asking, never asks: the sandbox and the guard
stay on in all),
blocked tools, goal, your own instructions, other folders it may write in, and
its folder. `A` gives or takes connectors and skills. An idle agent restarts
with the change and keeps its session; another engine or folder starts a new
one. A busy agent keeps the change for its next start. The name cannot change
(it is its folder, address and branch).

**API keys and variables.** Setup (`,`) → API keys: the model providers'
keys (OpenAI, OpenRouter, Google, Groq…) for the engines that read them from
their environment (OpenCode, Crush, pi, Qwen). They are this computer's, for
every office, stored 0600 under sb's `secrets/` folder, which no agent can
read, and never shown again; a value can also be `env:NAME` or
`op://vault/item/field`. An engine gets only its model's provider key when the
model names one (`openai/gpt-5`), else every key. Setup → Variables: the
office's environment variables (not secret), for every agent or the ones you
list. Both reach an agent at its next start. Also `sb apikey` and `sb env`.
Secrets an agent may use but never see: the Secrets view (`V`, below).

A key or variable that cannot be read when the agent starts (an `op://`
reference with 1Password locked, an `env:NAME` that is not set) is left out:
a yellow line in the agent's pane names the variables (never a value) and a
toast says so once per supervisor; fix it, then `r` restarts the agent.
Secrets an agent may use but never see: Setup → Secrets & runners (below).

**Updating sb.** After `./scripts/build.sh --install`, running processes still
run the old binary. Supervisors switch to the new one at their agent's next
start, the dashboard and the connector gateway on their own; to apply it at
once run **Office: apply the sb update** (or `sb update`): free agents restart
with their session resumed, old gateways and dashboards reload. The sidebar
marks an agent still on an old sb.

A restart keeps an agent's session, not what runs at that moment. An agent is
not free while it works, waits for your answer, runs a command in the
background (tests, a server) or has your unsent text on its prompt line; then
you choose, for each one: *now*, *when it is free*, or *leave it* (it updates
at its next start). `sb update --check` says what holds each agent,
`--when-free` and `--leave` answer for all, `--now NAME` restarts one whatever
it loses. `r` on an agent of the dashboard offers the same.

**Your shell's environment.** herdr inherits the shell it was started from,
every export of `~/.zshrc` included. Agents do not: they get the system's
basics (PATH, HOME, locale, terminal, proxies), the variables their own engine
needs to log in (for Claude Code `ANTHROPIC_API_KEY`, `CLAUDE_CODE_OAUTH_TOKEN`…,
for Codex `OPENAI_API_KEY`…), and what you put in Setup → Variables and API keys.
Nothing else.

**God powers.** The orchestrator runs the floor for you through its own tools:
start, stop and restart agents, edit them (role, goal, instructions, engine,
model, effort), pause and resume one or the whole office, and fire. Settings
(`,` then office settings) says which: start/stop, edit and pause are on by
default; fire, folders, permission modes, Docker and git over SSH are off
until you turn them on; its hires without your review are "Hire without
asking". With *God: Docker* or *God: git over SSH* on, it can give an agent
Docker through the office (`read` or `manage`) or git over SSH to its
project's remotes (`read`: fetch, or `write`: fetch and push), in
`hire_request` and later with `agent_edit` (`docker: off|read|manage`, `git:
off|read|write`). A write grant keeps the office's protections: main and
master are not pushed and nothing is deleted; those, and rules for other
repositories, stay yours (`sb access git allow`). A hire that asks for access god may not give,
or any hire while "Hire without asking" is off, waits in your review with the
access shown (Edit takes it out before you approve). An agent's sandbox is
never among them. A change applies at once, without a restart. Mail to an
agent that is not running starts it, resumed.

From a shell: `sb office settings` shows the office's settings, and flags
change them: `--power fire=on,docker=off` (start, edit, pause, fire, folders,
perms, docker, git, all), `--rules TEXT`, `--rules-file FILE` (`-` is stdin)
or `--add-rule LINE` for the house rules, `--auto-hires on|off`, `--agent-cap`
and `--office-cap` in USD, `--breaker steer|halt|stop`, `--graceful on|off`,
`--usage-alerts 80,95`, and `--json`. Nothing is saved if one value is wrong.
An agent can read them, never change them.

**Without sandbox.** In an agent's edit form, Sandbox → Off, or `sb edit
<name> --no-sandbox --confirm <name>` (Claude Code only, you only: the
orchestrator cannot ask for it). From its next start its shell runs like
yours: it can read and change every file you can, keys and logins included,
reach any server, and change the other agents' work and sb itself. Only the
guard on its file tools and the office's control files stay. Its sidebar
line says `⚠ no sandbox`. `--no-sandbox=false`, or Sandbox → On, puts it back.

**Permissions.** A worker's (Claude Code) permission prompt goes to your
queue, never through the orchestrator: a toast, the dashboard's approvals
(Hires view: allow once, always allow that rule until the worker restarts,
or deny with a note), `sb jump` and the phone, where the worker's own entry
asks. Its pane shows the same question. Answer in either: the first answer
wins and closes the other (an answer from the dashboard closes the pane's
dialog; one in the pane takes the request off the queue), and a late second
one is refused. A request also leaves the queue as soon as its agent moves on
(its call ran, its turn ended). The log (`permission-answered`) says where
each was answered and by whom. The orchestrator keeps working meanwhile. `sb config
set approvals orchestrator` also opens the question in the orchestrator's
session (its `human_permission` dialog, as before): that dialog closes by
itself when you answer elsewhere first. `sb` writes the question, with the
whole command, and takes the answer: the orchestrator cannot change either.
Other engines ask in their own pane.

**Seeing them work.** In Agents the panel shows the selected agent's screen,
live. `←→` switch to its info and to its role prompt as sent, `z` shows the
panel alone, and `w` shows every agent's screen at once.

**Setup (`,`).** The office's settings (house rules for every agent, project
folder, hires, spending caps, long notes) and what this machine has or lacks:
sandbox, MemPalace, shortcuts, sidebar, engines. Enter on a missing one opens
a tab that runs its install command, after showing it to you.

**Phone.** `sb phone on` (or Setup) shows the office in Herdr Mobile, the
official app. The app talks to herdr-core, not to the herdr TUI, so `sb` keeps
one terminal per agent there. Each reports its agent's state (needs you, done,
working, idle) and, while you look at it, shows the agent's pane at the phone's
size; the pane at the desk gets its size back when you leave. An `office` entry
lists what waits for you: hires, mail, an agent stopped by its cap. The phone
gets in over your own SSH, and whoever can do that controls the computer as you
do. Steps in Spanish: [docs/MOVIL.es.md](MOVIL.es.md).

**Worktree per agent.** `--worktree` (also `worktree: true` in the
orchestrator's `hire_request`, a y/N question in the interactive hire and
in the hire review's `e` edit, `sb hires edit <name> --worktree on|off`)
gives the agent its own `git worktree` of the folder's repository, on branch
`sb/<name>/work` from the project's current HEAD (branch and commit are recorded),
outside both the hive and the project; the agent works there. Only offered
when the folder is a git repository with a commit. A re-hire reuses the
registered worktree on `sb/<name>/work` (a checkout on another branch, or a stray
folder at that path, is refused). If the agent fails to start, a worktree
made for it is removed again, and its new branch too. Firing keeps the
worktree unless asked (`--remove-worktree`, or y in the fire popup);
uncommitted changes block the removal unless `--force`, and the branch is
never deleted. `sb manage` shows the branch in the task column. herdr's own
`worktree.*` API opens a workspace per worktree, which does not fit agents
that live as panes in the office's workspace, so sb runs `git worktree`
itself.
A worktree agent can commit only to branches under `sb/<name>/`, its own:
hooks, config and every other ref of the repository, other agents' branches
included, stay read-only (`worktreeGitScope` has the details).

`sb worktrees` lists every agent worktree of the office and every
`sb/<name>/work` branch of the repositories it knows (the worktrees'
records and the office's project), whether the agent was fired, whether the
branch is merged into its base (the branch the project was on when the
worktree was made), uncommitted changes, commits ahead and the age of its
last commit (`--json` for scripts). `sb worktrees --prune` removes the
worktree and the branch of fired agents whose branch is merged and clean,
after listing them and a `y` (`--yes` skips the question); anything else is
kept.

**Reviewing and landing an agent's work.** The **Changes** view (`C`) lists
every repository of the office (the project folders and the folders the agents
work in), and under each its branches:

- the branch of each checkout, with the agents working there (an agent needs no
  sb worktree to be listed), and each agent's worktree branch;
- branches pushed through the office's [git access](office-access.md) in the
  last 14 days, by whom; those last checked out there and not merged yet; and
  local ones with an open pull or merge request.

A row shows commits ahead of and behind its base (its request's target, else
the main branch), lines, files, what is not committed or not pushed, god's merge
request, conflicts with other agents, and its **pull request or merge request**:
pipeline, approvals, open threads and what blocks it, whoever opened it (it is
matched by source branch). Agents and projects in no repository are listed below
with the reason. sb never fetches: what it says of the remote is as of the last
fetch or push there.

GitHub is read with `gh`, GitLab with `glab` or, when that cannot, with the
token of a GitLab connector (`gitlab` or `gitlab-api`); each needs its login for
your host (`gh auth login --hostname H`, `glab auth login --hostname H`). A
remote on any other host is never asked, since an agent in the checkout can edit
its remotes; the repository's heading says so. They are read every minute while
the view is open, or with `r`; `o` opens the one selected in the browser.

`v` shows the **branch tree** instead of the list: every local branch of each
repository under the one it was cut from, with the agents that have it checked
out now and their state (`● ann working`), the commits it adds to its parent
(`+3`), its merge request and its last commit. Git does not record what a branch
was cut from; sb works it out from the history, the worktree's record, the merge
request's target and the reflog. When none says (two branches share commits and
both went on) it hangs from the main branch with a note, `2 commit(s) also in
X`. Branches already merged that nobody is on, those past the 40 last touched,
and those only on the remote are counted below the tree.

Enter opens its files,
Enter again a file's diff (side by side when the window is 140 columns or
wider; `s` switches). `m`, `p`, `t`, `u`, `K` and `X` are for an agent's own sb
worktree. In a diff, ↑↓ move, space marks a range, `c` writes a
comment on it, `R` sends every comment to the agent as one hive message
(file:line, the quoted lines, your comment), or as a note into its current
turn when it is working and the review is short. `m` merges, `p` opens a
pull or merge request, `t` only tests the merged result, `X` declines god's request,
`u` reruns the worktree setup, `K` lists its turn checkpoints. From a shell:

```sh
sb merge jim [--squash|--rebase|--pr] [--base main] [--test RUNNER|CMD] [--force] [--dry-run] [--cleanup|--keep]
sb merge jim --ask-description   # asks jim to write PR.md in its folder first
sb merge requests | reject jim | overlaps | pr-checks jim
```

The merge is tried in a temporary worktree at the base's tip (the base's
upstream is fetched, never pulled, and you are told when it is ahead):
conflicts are listed and nothing moves; else the tests run there (a runner
from *Secrets & runners* by name, with its secrets, or a shell command) and a
failure stops it unless `--force`. Only then does the base move, by a
fast-forward to the tested result (where the base is checked out, git
refuses to overwrite your uncommitted changes). Modes: a merge commit
(default), `--squash` (one commit, the message from the agent's `PR.md` or
its commit subjects), `--rebase` (its commits replayed, linear history).
`--pr` pushes the branch to the base's remote and opens a pull request with
`gh`, or on GitLab a merge request with `glab` or the connector, title and body
from the agent's `PR.md` (first line the title) or drafted from its commits;
Changes then shows its state, and `sb merge pr-checks <agent>` its checks. After a landed merge the cards for that branch
(a `branch` field, or the agent's own cards in progress) are marked done, god
is told, and sb offers to delete the worktree and branch. Only you merge:
agents cannot (sandbox), and god's `merge_request {agent, mode}` tool only
files a request that waits in the Changes view (badge on the sidebar); its
`branch_diff {agent, stat_only?}` tool reads a branch (60 KB at most).

**Conflicts between agents.** Every minute the dashboard compares the
agents' branches pairwise: files both changed, and which of them would
conflict when both are merged (a three-way merge into a throwaway index,
cached by the branches' commits). The Changes view warns on both rows, and
god gets one mail per new conflict with a suggested merge order (the
smallest change first, then the other merges the base and resolves).

**Worktree setup, teardown and ports.** `sb worktree config --setup "npm ci"
--teardown "docker compose down" --env-template .env.example --ports 10`
sets the office's commands (a repository may commit the same keys in
`.sb/worktree.json`; the hire and edit forms set an agent's own, which win).
The setup runs once in a new worktree before the agent starts, in a sandbox
like the agent's, its output in `agents/<name>/worktree-setup.log`; it runs
again when the command changes, or with `u` / `sb worktree setup <name>`.
The teardown runs before the worktree is removed. Each worktree agent gets
`SB_AGENT`, `SB_WORKTREE` and its own block of ports (`PORT` =
`SB_PORT_BASE`, `SB_PORT_COUNT`, from 20000 up, kept until its worktree is
removed), so parallel dev servers never collide; the env template is copied
from your checkout to the worktree (`.env.example` becomes `.env`) with
`${PORT}`, `${SB_PORT_BASE}`, `${SB_PORT_COUNT}`, `${SB_AGENT}` filled in.
`sb worktree env <name>` prints what it gets.

**Checkpoints.** At the end of each turn of a worktree agent (its Stop hook)
its files, uncommitted and untracked included, are snapshotted on a private
ref `refs/sb/<name>/turn-N` (a commit built in a throwaway index: the working
tree, index and branch are untouched; a turn without changes makes none; the
last 20 stay). Inside the sandbox the hook cannot write `refs/sb/`, so it
queues the turn in the worktree's git folder and sb files it when it next
reads them. `K` in the Changes view (or `sb worktree checkpoints|rollback
<name> [N]`) rolls the files back to a turn after a confirm: what came after
is removed, the state before is kept as a new checkpoint (so it can be
undone), the branch and its commits stay, and the agent is told. A working
agent must be halted first.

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
  folder). Opening one binds the focused workspace to it (a workspace of
  its own when another running office lives there) and starts or resumes
  its orchestrator.
- **Office: close** stops the office's agents. Folders, mail and memory
  stay.
- **Renaming an office**: `r` in the picker, or
  `sb office rename <old> <new>`. The new name follows the rules of a new
  office (unique in the herdr session). Only a closed office is renamed: if
  it is open, the picker offers **Close and rename**, and the command wants
  `--close`. The office's folders move at once (its hive, and its secrets
  and worktrees outside it), and sb updates every path it keeps: launch
  specs, roles, the agents' CLI configs, schedules, connectors, the
  worktrees' git records (`git worktree repair`), the workspace bindings
  and the open list. herdr workspaces that still carry the old name get the
  new one. Claude conversations of agents working inside the hive (the
  orchestrator, worktrees) are copied to the folder Claude looks in from
  the new path, so they resume. Agents keep their names; their herdr names
  become `<new>_<name>`. History (`log.jsonl`, mail) keeps the paths it was
  written with. `default` cannot be renamed: it is the hive sb falls back
  to; export it and import it under another name instead.
- Every other action uses the office of the focused workspace. With none,
  it opens the picker first. There is no hidden default office.
- The office from before offices existed is listed as `default`.
- Several offices can run at once, each in its own workspace(s). Opening
  another office while one runs asks first: **Keep it running and open the
  new one** (Enter, the default), **Close it and open the new one** (`c`),
  or Cancel (Esc). The picker marks running offices `● running`; `c` there
  closes the selected one. `sb office open <name>` keeps the others running;
  `--close-others` closes them first.
- **An office stays in one workspace.** An agent that starts (a restart, new
  mail for an offline one) opens in the office's workspace; if herdr no
  longer has it, in the one where the office's agents run, the
  orchestrator's first. A new workspace is made only when there is neither.
  Every change goes in the log (`workspace`: old, new, reason, trigger).
  Move an agent's pane with `herdr pane move` and sb follows it; when all of
  them have moved, the office moves too.
- **Moving agents.** `sb move <name> <workspace | here | office | new>`, or
  *Move … to another workspace* in the agent's menu, moves the running pane:
  no restart, and what it runs goes on. **Office: gather** (`sb office
  gather`) brings every agent back to the office's workspace.
- **While you were away.** `sb away` (`W` in the dashboard, *Office: what
  happened while I was away*) says what the office did since your last visit:
  the decisions that wait for you, who is blocked and why, what was finished,
  the pushes and merges, who came and went, and the cost per agent. An hour
  without a key or click in the dashboard is an absence; when you come back its status line says it
  in short. `--since 3h` (or `2d`, `09:00`) counts from another moment,
  without the cost; `--json` is for scripts. Pushes are the ones that went
  through the office's git access, merges and pull requests the ones sb made.
- **Office templates.** Set one office up, then start others like it:

  ```sh
  sb office template save web --git-from jim   # from this workspace's office
  sb office template list · show web · rm web
  sb office new shop --project ~/shop --template web
  sb office template apply web shop            # to one that exists
  ```

  A template keeps the settings (god powers, house rules, models, caps), the
  policy, the connectors and, with `--git-from`, an agent's git rules, which
  every new agent then starts with (its own name takes the place of that
  agent's in branch names). Secrets stay out: `env:` and `op://` references
  go along, and it says which values to set again. A grant to a named agent
  does not go along; everyone's and the orchestrator's do. The *New office*
  form offers the templates too.
- **Where an office opens.** By default each office opens in a clean
  workspace of its own (its own workspace again when herdr still has it and
  holds only its tabs), never in the one you are in, so shells and old tabs
  are not mixed with its agents and several offices stay open side by side.
  `sb office tabs ask|close|keep` (or `sb office open <name> --tabs ...`)
  opens it in your workspace instead and decides what happens to the tabs
  open there: `ask` lists them in the Offices dialog (idle shell or what
  runs; closing a running one kills it) and offers Own workspace, Close them,
  Keep them and "remember this choice"; `close` closes them; `keep` leaves
  them. `sb office tabs own` goes back to the default, `sb office tabs`
  shows it. The tab you run sb in, the tabs of open offices and sb's own
  panes are never closed, and nothing closes unless you chose `close` (or
  answered Close): without a screen to ask on (plain CLI, phone, startup),
  `ask` keeps the tabs and prints how many.
- herdr agent names are unique per server, so an agent of an office other
  than `default` runs in herdr as `<office>_<name>` (for example `acme_god`;
  a name longer than herdr's 32 characters ends in a short hash). You, the
  Office view, mail and the agents themselves still use its own name (`god`,
  `jim`); only herdr's own commands (`herdr agent get acme_god`) see the long
  one. Agents of `default` keep their plain names, and an agent still
  running under its plain name from an older sb is recognised and gets the
  new name at its next start.

The orchestrator works in its own hive folder, never in `$HOME`. sb
accepts Claude's trust dialog for that folder in Claude's config
(`projects[<dir>].hasTrustDialogAccepted`). It does this only for folders
sb owns. Workers work in the folder you give them, else in the office's
project. Claude asks once to trust a project folder of yours, as usual.

#### Moving an office to or from the app

`sb office export <name> [-o FILE]` writes the office to one `.sboffice`
file; `sb office import <file> [--name N] [--project DIR] [--include-large]
[--no-research]` makes it a new office here. The original Scranton Branch app reads and writes the same
file (Settings → General → Move this office). `sb office import` with no
file lists the app's offices on this machine (from WSL it reads
`/mnt/c/Users/*/AppData/Roaming/Scranton Branch`, on Linux
`~/.config/Scranton Branch`; `SB_APP_DATA` overrides it) and imports the
one you pick, reading the app's folders only. An app office folder works as
the argument too.

What moves: agents (role, goal, engine, model, folder as
`{{PROJECT}}/sub`, worktree), mail history, tasks, board, research,
`memory.md`/`identity.md`, the office memory rows, caps, a cost summary
(kept in `hive/imported/cost.json`, never counted against caps),
connectors and skills by name. What does not: secret values (the import
lists the ones to set again; `op://` references are kept), session ids
(every agent starts a fresh session), the app's MemPalace. Windows paths
become `/mnt/c/...`; engines sb lacks (antigravity, custom) run on claude
with a warning. Imported agents start offline. The format is documented in
`internal/transfer/format.go`.

From the app, its own MCP servers (Connections → MCP) come with their
command, every argument (a wrapper such as `caveman-shrink` keeps the
server it wraps), their plain env values and who may use them. A command
the app kept for Windows (`cmd /c npx ...`, `npx.cmd`, `C:\...` paths) is
made one this machine runs, with a note. Its REST APIs (Connections → REST
APIs, e.g. a Jira `custom-rest`) become REST connectors with their base
URL, auth, agents and level (read-write lets agents send POST, PUT, PATCH
and DELETE). The app keeps their keys encrypted with the OS key store,
which only the app can read, so each one comes as "needs its key": set it
with `sb connectors edit <id> --token TOKEN`. Turned-off servers and APIs
stay behind, with a note.

Big offices: a file over 32 MiB, or one past 256 MiB for the whole office,
is left out instead of stopping the import. Agents, mail, board and tasks
go first, research last, so research is what gets left out. The import
ends with the list of what was left out (path, size, why), and the
office's `hive/imported/manifest.json` notes it too. `--include-large`
brings every file, whatever its size: files over 32 MiB are then copied as
they are, without being scrubbed of secrets. `--no-research` leaves
research out entirely. The TUI import dialog has the same two switches.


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
A halted agent stays halted (HALTED in Office: manage, its mail waits) until
`sb unhalt <name>`, `h` again in Office: manage or the halt action again.
Your halt and the cost breaker's are separate: `sb unhalt` does not lift the
breaker (`sb limits reset` does), and the other way round.
### Hire requests

When an agent (god, usually) asks for a new agent with `hire_request`, nothing
starts until you decide. You get a toast ("Hire request: pam (tester)") and the
request waits at the top of **Office: manage** (prefix+d, or the
**Office: review hires** action): `y` approve, `n` reject (with a reason,
which goes back to the requester as `act=refuse`), `e` edit the role, engine or
folder first, `Y` approve all. From a shell: `sb hires list|show|approve|reject|edit|auto`.
`sb hires auto on` (office.json `auto_approve_hires`) lets god's requests start
at once. Approved agents get the same sandbox and guard as any other. An agent
can only ask for a folder inside one of the office's project folders, its
`research/`, or the folder of a worker already on the floor (one you gave
it); `/`, your home folder and the hive are always refused.

**Several repositories.** A product split in repositories side by side (a
backend beside the frontend) is one office with several project folders:
`sb office project add ~/acme-backend` (or Setup → *More project folders*,
comma separated; `sb office project list`, `sb office project remove DIR`).
The main one (`--project`) is where new agents start; the orchestrator may
hire and start temps in any of them, its prompt names them, and God's Git
power gives an agent read rules for the other projects' remotes besides
its own project's (read or write). The parent folder stays out: only the
folders you list.

The same queue holds two other requests, approved and rejected the same way:
a **temp** (below) and an **archive request**: god asks to let an agent go,
with a reason, and the agent leaves only when you approve it. Approve all and
`sb hires auto` never approve an archive. Enter (or `sb hires show <name>`)
reads the whole request.

### Temps: agents for one job

A temp is hired for one job, gets it by mail, and is archived when it reports
`done`: its pane closes and its folder, with its mail, moves to
`hive/archive/`. Its deliverables in `research/`, its git worktree and its
branch stay. It runs in the same sandbox as any agent and gets at most the
connectors of whoever asked for it.

```sh
sb temp hire "write the changelog for 2.0" [--like jim] [--cwd DIR] [--cap 200000]
sb temp                    # who is at work, and the limits
sb temp archive <name>     # let one go now
sb temp max 4              # how many at once in the office (default 4, up to 16)
sb temp quota jim 1        # jim may ask for temps too (default 0: only god may)
sb temp idle 20            # archived after this many idle minutes without its done
sb temp cap 500000         # token cap for each (0: none; warned at 80 %)
```

god asks with `temp_request`; the request waits for you like a hire, unless
`sb hires auto on`. Another agent needs a quota, and its requests always wait
for you. A temp cannot start temps. Whoever asked for it gets the result, and
hears why when it was stopped without one (idle, over its cap). A temp you
hired reports to your inbox.

### Schedules

A task or a message to an agent on a clock, kept per office
(`hive/control/schedules.json`, which agents cannot write):

```sh
sb schedule add "run the tests and report" --to jim --every 2h
sb schedule add "plan the week" --weekly "mon 09:00"      # also "weekdays 09:00", "daily 18:00"
sb schedule add "check the release" --cron "30 9 1 * *" --to temp   # a new temp per run
sb schedule add "stand-up in 10 minutes" --at 09:50 --message       # once; a message, not a task
sb schedule [list] | edit <id> … | pause <id> | resume <id> | run <id> | remove <id>
```

`--to` is an agent (default: god), `temp`, or `temp:<agent>` (a one-job copy
of that agent). Runs arrive as mail from `scheduler` and their answers go to
god. Times are local. god has a `schedule` tool for the same list (at least 5
minutes between runs). Two come built in and switched off: `ops-standup`
(hourly, skipped when nothing happened since the last one) and `heartbeat`
(a digest for god when the floor has been quiet for 5 minutes).

There is no daemon. While an office is open and has a schedule switched on or
a temp at work, one process (`sb schedule wake`, held by a lock) keeps the
time; it ends when the office closes or is paused. If it dies, the next agent
event runs what is due and starts another. Nothing runs while the office is
closed: an interval that passed meanwhile runs once when it opens, a calendar
time or a one-off only if it is less than 6 hours late. A run is skipped while
the previous one is still unread or its temp still works.

### Triggers: work from outside

A trigger turns something outside the office into a request to an agent
(`--make message`, the default), a task card (`task`, the default for
issues) or a temp for one job (`--to temp` or `temp:<agent>`). The text comes
from a template filled with the payload's fields (`{{issue.title}}`,
`{{_json}}` for all of it) and reaches the agent fenced as external data,
from the sender `trigger`; answers go to god, like a schedule's.

```sh
sb trigger add webhook --to jim --template "Deploy {{service}} at {{sha}}"   # prints its URL (with a secret token)
sb trigger add webhook --auth hmac            # X-SB-Signature: sha256=<hex HMAC-SHA256 of the body>
sb trigger add webhook --auth github --make task   # GitHub's webhook secret (X-Hub-Signature-256)
sb trigger add webhook --auth gitlab --make task   # GitLab's secret token (X-Gitlab-Token)
sb trigger add webhook --auth bitbucket       # Bitbucket Data Center's webhook secret (X-Hub-Signature)
sb trigger add github --repo acme/app --label agent --to jim      # polled with gh every 2 min
sb trigger add gitlab --repo acme/web/app --label agent --host gitlab.example.com   # polled with glab
sb trigger add linear --label agent --team ENG                    # key in the vault: sb secret set LINEAR_API_KEY
sb trigger add slack --to god                 # Socket Mode; tokens in the vault (below)
sb trigger [list] | show <id> | on <id> | off <id> | rm <id> | test <id> [JSON] | history [<id>] | listen [ADDR]
```

- **Webhook**: `POST http://127.0.0.1:8787/hooks/<id>/<token>` (or
  `/hooks/<id>` with a signature header). A wrong token or signature gets a
  bare 401 and goes in the history; at most 20 fires a minute per trigger;
  bodies up to 1 MiB; GitHub's `ping` is answered and fires nothing. The
  listener binds to 127.0.0.1. To reach it from outside, run a tunnel to
  that port (cloudflared, ngrok, `tailscale funnel`); sb opens none.
  `sb trigger listen 0.0.0.0:8787` binds elsewhere (it warns).
- **GitHub / GitLab / Linear**: every open issue with the label fires once.
  When the card it made changes status (or the agent answers the request it
  made), a comment goes back to the issue ("task h-4 is now doing (jim)").
  GitHub uses your `gh` login, or a `GH_TOKEN` from the vault
  (`--key-secret NAME`). GitLab uses `glab` (any version: it goes through
  `glab api`) on `--host` (default `gitlab.com`; subgroups are fine in
  `--repo`), with glab's own login for that host
  (`glab auth login --hostname H`) or a `GITLAB_TOKEN` from the vault
  (`--key-secret NAME`, a token with the `api` scope).
- **Slack**: create a Slack app with Socket Mode on, an app-level token
  (`connections:write`) and a bot token (`app_mentions:read`, `im:history`,
  `chat:write`), subscribe to `app_mention` and `message.im`, then
  `sb secret set SLACK_APP_TOKEN` and `sb secret set SLACK_BOT_TOKEN`. A
  mention or a DM goes to the trigger's agent, or to the one it starts with
  (`jim: check the build`); the bot answers in the thread, and every reply of
  that agent is posted to the same thread. `--channels C1,C2` limits it.

The triggers, their tokens, what they fired and their history (last 200)
live in the office's secrets folder, which no agent can read. Tokens for
Slack, Linear and GitHub are read from the vault when used and never
written elsewhere. One process per open office, `sb trigger serve` (under a
lock), serves the webhooks, keeps the Slack sockets and polls; the router
starts it while a trigger is on, it ends when the office closes, and it
continues as the new sb after an update. In Office: manage, `S` then `v`
shows the **Triggers** section: `n` new, `p` on/off, `t` test, `d` remove,
Enter details and history. A paused office fires nothing (the history says
so).

### Closing time

`sb office close --graceful` (or `sb stop-all --graceful`, the **Office:
closing time** action, or *Closing time* in the dashboard's `:` menu) asks
every running agent, by hive mail, to finish its step, commit its work in
progress on its branch when it works in a worktree, write its state and
next steps in `memory.md`, and answer `ACK` with `hive_reply`. Busy agents
get it at their next step, idle ones are woken. sb waits for every ACK
(an agent whose pane went away is not waited for), at most
`closing_timeout_secs` (default 300; `--timeout 2m`), printing or toasting
the progress, then closes. `sb office close --cancel` stops a closing time
that waits and tells the agents to go on. `sb office graceful on` (or
*Graceful close* in the office settings) makes it the default for close and
stop-all; `--now` skips it.

### Pause, and changing your mind

`sb pause` (or `P` in Office: manage, or the **Office: pause** action) pauses
the whole office: running turns end, then no mail wakes anyone and no
schedule, temp or auto-approved hire starts. Sessions stay, and what you type
to an agent is still delivered. `sb resume` delivers what waited.
`sb pause <agent>` is stricter: its tool calls are refused too.
`sb gate <agent> <tool>` refuses one tool (`off` frees it). The pause, your
halt and the cost breaker's are three separate states: lifting one leaves the
others.

```sh
sb task                                  # the cards, and the requests nobody answered yet
sb task cancel T12 "not needed"          # a card, or a request by its message id
sb task supersede T12 "do it in Go"      # replaces it: the old one is closed, the new one sent
sb task reopen T12
```

Cancelling tells the agent to stop, or just takes the request out of its
inbox when it never saw it. Finished work is never taken back. A cancelled
card stays cancelled even if god rewrites `tasks.json` with it; only you
reopen it. Agents have `task_cancel` for the requests they sent.

### Output for programs (`--json`)

The text of `sb status`, `sb office list`, `sb hires list` and `sb avatars`
is for people and may change. For a program that reads them (a Stream Deck
plugin, a status bar, a script), each takes `--json` and keeps its shape:
fields may be added, never renamed or removed. `sb status --json` carries
`"v": 1`, the format's version.

```sh
sb status --json        # the office, its agents and what waits for you
sb office list --json   # every office: open?, bound workspace, project
sb hires list --json    # hire requests waiting for you
sb avatars --json god jim:"qa tester"   # portraits as 14x14 "#rrggbb" pixels
```

`memory` in `sb status --json` is the shared memory's index: `last_indexed`,
`failing_since` (null while it works), `waiting` (notes not indexed yet) and
`error`. `sb waiting --json` is what waits for you in every open office:
`line` ("2 approvals, oldest 12 min") and `items`.

`sb status --json` gives, per agent: `name` (what sb commands take),
`herdr_name` (herdr's, `<office>_<name>`), `display`, `number` (its Alt+N,
0 past 9), `role`, `engine`, `state` (the dashboard's: `offline`, `crashed`,
`approval`, `HALTED`, `paused`, `breaker`, `limited`, else herdr's `idle`,
`working`, `blocked`, `done`, `starting`), `reason` (why it does not move:
`waiting for tests`, `waiting for you`, `waiting for pam`, `usage limit until
15:00`…; `""` when it works or has nothing to wait for), `herdr_state`, `god`, `live`,
`pane`, `workspace`, `unread` (new messages and unanswered requests), `mail` (the same by state:
`new`, `seen`, `in_progress`; and `notices`, shown and needing no answer, and `waiting_for`), `held` (why its mail waits though it is idle:
`dialog`, `halted`, `paused`, `breaker`, `limit`, `backoff`, `draft`), `asking`, `halted`, `paused`, `crashed`,
`cost_state`, `sandbox`, `task`, `color` (256-color index), `color_hex` and
`icon`. `approvals` holds `total`, `permissions` (the workers' permission
requests: `id`, `agent`, `tool`, `summary`, `at`) and `hires`. In
`sb avatars --json` each portrait has `name`, `role`, `color`, `color_hex`,
`icon`, `prop` and `pixels` (rows of 14, `""` for transparent).
