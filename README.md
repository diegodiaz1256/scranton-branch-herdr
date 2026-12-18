# scranton-branch-herdr

A [herdr](https://herdr.dev) plugin that brings Scranton Branch's team layer
to herdr's TUI: an orchestrator (god), hive mail between agents, a tool
guard, an OS sandbox for every agent, shared memory, connectors, skills and
a cost breaker.

It is one static Go binary, `sb` (about 16 MB, CGO off), with no Node,
Electron, Python or resident daemon. herdr does the terminals, panes, agent
states, safe prompt delivery, notifications and restore. `sb` adds only what
herdr lacks.

**Contents:** [Install](#install) ·
[Architecture](#architecture) ·
[Security model: sandbox, permissions and policies](#security-model-sandbox-permissions-and-policies) ·
[Use](#use) · [Manage it from herdr's UI](#manage-it-from-herdrs-ui) ·
[Connectors](#connectors) · [Secrets and runners](#secrets-and-runners) ·
[Office access](#office-access-git-over-ssh-docker-web-tools-default-models) ·
[Sensitivity zones](#sensitivity-zones-company-ai-policy) ·
[Skills](#skills) · [Semantic memory](#semantic-memory-mempalace) ·
[Cost](#cost-the-breaker-and-usage-limits) · [How it works](#how-it-works) ·
[Development](#development) · [Releases](#releases)

## Install

Step by step for a new computer, with updating, moving your offices and
troubleshooting: [docs/INSTALL.es.md](docs/INSTALL.es.md) (Spanish).

You need herdr 0.9.5 or later on Linux, WSL or macOS, and Go 1.26 or later
to build from source.

### From a release (no Go needed)

Each release on GitHub has a ready plugin folder for Linux and WSL (amd64,
arm64) and macOS (Intel, Apple silicon; frozen, see [macOS](#macos)), with a `SHA256SUMS` file.
`scripts/install.sh` picks the archive for your machine, checks its
checksum, unpacks it to `~/.local/share/scranton-branch-herdr` and installs
`~/.local/bin/sb`:

```sh
curl -fsSL https://raw.githubusercontent.com/diegodiaz1256/scranton-branch-herdr/main/scripts/install.sh | sh
herdr plugin link ~/.local/share/scranton-branch-herdr    # once
sb doctor
```

`sh install.sh --version v0.2.0` installs a given release, and `--dir DIR`
picks another folder. Running it again updates in place (the previous
folder is kept as `<dir>.old` until the next update), so the plugin link
stays valid; then run `sb update` (see *Updating sb*). To do it by hand,
download `scranton-branch-herdr_<version>_<os>_<arch>.tar.gz` and
`SHA256SUMS` from the release, run `sha256sum -c --ignore-missing SHA256SUMS`
(macOS: `shasum -a 256 -c`), unpack it anywhere, then run
`./scripts/build.sh --install` in it (in a release it installs the
prebuilt `bin/sb` and builds nothing) and `herdr plugin link` it.

### From source

```sh
git clone https://github.com/diegodiaz1256/scranton-branch-herdr.git && cd scranton-branch-herdr
./scripts/build.sh --install       # -> bin/sb and ~/.local/bin/sb
herdr plugin link "$PWD"           # plugins are global to your user
sb keys install                    # optional: the Alt shortcuts
```

On Linux and WSL, agents need bubblewrap (macOS: see below). sb refuses to start an agent
without an OS sandbox:

```sh
sudo apt install -y bubblewrap socat     # Fedora: dnf, Arch: pacman -S
bin/sb sandbox                           # shows what agents will get
```

Then `sb doctor` checks the whole setup without opening anything: the OS
sandbox (bwrap and user namespaces), herdr's version and socket, that the
plugin is linked to this checkout and enabled, the Alt shortcuts, each
engine on PATH and whether its login file exists (only looked for, never
read), that the `sb` on PATH and the agents' `~/.local/bin/sb` are this
build, each office's connector gateway, and supervisors still running a
replaced sb. Each problem comes with the command that fixes it; it exits
with status 1 when a check fails (warnings do not), and `sb doctor --json`
prints the checks for scripts. The dashboard's Setup view lists the same
checks.

Do not let herdr resume sb's agents itself (`herdr integration install
claude` with `resume_agents_on_restore`): herdr would start a bare `claude
--resume`, without sb's `--settings` and `--mcp-config`, so without the
sandbox, the tool guard or the hive tools. sb resumes its agents itself.

### macOS

**macOS is frozen for now.** Releases still ship darwin binaries
(cross-compiled and vetted on Linux) and the code below is there, but the
macOS tests no longer run in CI by default, a few known macOS test failures
are not being worked on, and nobody runs a full office on a Mac every day:
treat it as unsupported until it is unfrozen. Nothing macOS-specific blocks
CI or a release.

```sh
brew install go git                         # Go 1.26 or later (or https://go.dev/dl)
curl -fsSL https://herdr.dev/install.sh | sh    # herdr 0.9.5 or later; see herdr.dev for other ways
git clone https://github.com/diegodiaz1256/scranton-branch-herdr.git && cd scranton-branch-herdr
./scripts/build.sh --install                # bin/sb and ~/.local/bin/sb (put ~/.local/bin on PATH)
herdr plugin link "$PWD"
sb doctor
```

Or, without Go, the release installer: see [From a release](#from-a-release-no-go-needed).

What differs from Linux:

- **Sandbox**: seatbelt (`sandbox-exec`, shipped with macOS) instead of
  bubblewrap; there is nothing to install. sb builds a profile with the same
  rules (write only where the agent may, other agents' folders and the
  office's controls read-only, `~/.ssh`, cloud logins and the Docker sockets
  unreadable) and `sb doctor` probes it with a trivial command. `sandbox-exec`
  cannot nest: if sb itself runs inside another sandbox, the probe fails and
  sb refuses to start agents (fail closed). Apple marks `sandbox-exec`
  deprecated, but it still works and is what Claude Code and Codex use too.
- **Claude's login** is in the macOS Keychain, not in a file: `sb doctor`
  does not look for it (it says so). Run `claude` once in a terminal and sign
  in.
- **Unix sockets**: macOS limits a socket path to 104 bytes. sb keeps its
  sockets (connector gateway, SSH relay, Docker proxy, herdr proxy) in
  `<state>/run`; when that would be too long for your home folder (or
  `SB_HOME`) it uses `~/.sb/run`, then `/tmp/sb-<uid>/run`.
- **Docker**: Docker Desktop (`~/.docker/run/docker.sock`), Colima, OrbStack,
  Rancher Desktop and Lima sockets are found and denied to agents unless the
  office gives them Docker access.
- **Updates**: there is no `/proc`; `sb update` and the supervisors use `ps`
  and the installed binary's modification time to find old sb processes.
  Dashboards reload themselves within seconds instead of being closed and
  reopened (their pane cannot be read from outside on macOS), and `sb update`
  says how many.
- Everything else (herdr, offices, the hive, schedules, triggers, cost) is
  the same code.

CI (`.github/workflows/ci.yml`) runs `gofmt`, `go vet` and the whole `go test`
suite on ubuntu-latest, and cross-builds and vets for darwin on Linux. The
macOS job is frozen: it runs only when started by hand (Actions → CI → Run
workflow → *macos*) and never fails the workflow. When it ran, it covered the
seatbelt profile (exercised by the real `sandbox-exec`) and the `ps`-based
process code. **Not tested live on macOS**: a real
herdr server and plugin link, agents running inside seatbelt end to end,
Docker Desktop/Colima proxying, the SSH relay's peer check, voice/phone
bridging, the `scripts/e2e*.sh` suites (they use bubblewrap and `setsid`),
and where herdr and herdr-core keep their sockets and state on a Mac (sb
assumes `~/.config/herdr`). If something misbehaves, `sb doctor` first, then
open an issue.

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

## Security model: sandbox, permissions and policies

Every agent runs with the least it needs, and every widening is a switch
that you (or god, if you gave it that power) turn on for one agent. The
same rule holds at each layer: if a layer cannot be set up, the agent does
not start (fail closed).

```mermaid
flowchart TB
    tc["an agent's tool call or shell command"]
    tc --> perm["1. Engine permission mode: auto, ask, acceptEdits or never<br/>(ask: the question goes to your queue)"]
    perm --> guard["2. sb tool guard (PreToolUse hook)<br/>path containment, control files, other agents' folders, git, labels"]
    guard --> os["3. OS sandbox<br/>bubblewrap · seatbelt · Claude Code's sandbox<br/>writes fenced, keys and logins hidden"]
    os --> chan["4. Office channels (outside the sandbox)<br/>connectors · runners · git over SSH · Docker proxy · SSH relay · web tools"]
    chan --> pol["5. Office policy (sensitivity zones)<br/>clearances, labels, AI gateway, mail rules, egress"]
    pol --> out(["outside world"])
    guard -. "refused, with the reason" .-> tc
    chan -. "your approval when a rule asks for it" .-> human(["You"])
```

1. **Permission mode** (per agent, Claude Code): `auto` (the default:
   bypassPermissions), `ask`, `acceptEdits` or `never`. The sandbox and the
   guard stay on in all four; the mode only decides whether the engine asks
   before a tool runs. A question goes to *your* queue (see
   [Approvals](#approvals-who-answers-a-permission-question)).
2. **Tool guard** (`sb hook claude|codex|gemini`, before every tool call):
   writes only inside the agent's roots, never in the office's control files
   or another agent's folder, reads denied on the secrets folder and on what
   the policy labels above the agent's clearance, no git when the agent's
   Git capability is off. It reads its rules from `guard.json`, which the
   agent cannot change, and fails closed when it cannot. Engines without
   hooks (grok, copilot, cursor, crush, agy, pi) have only the OS sandbox.
3. **OS sandbox**: bubblewrap on Linux and WSL, `sandbox-exec` (seatbelt) on
   macOS, Claude Code's own sandbox for Claude (configured by sb in the
   agent's `settings.json`: `failIfUnavailable`, no unsandboxed commands).
   Without one sb refuses to start an agent; only you can turn it off for
   one Claude agent.
4. **Office channels**: everything that needs a key or reaches something
   powerful (a model provider, a git remote, the Docker daemon, a connector)
   goes through a process of sb outside the sandbox that checks the agent's
   rules, logs the call and holds the key. The agent never does.
5. **Policy** (optional, per office): confidentiality levels, labels and
   clearances, enforced at start, in the sandbox, in the gateway, in mail
   and in the prompt. See [Policies](#policies-sensitivity-zones-in-short).

### What every agent gets, and what it never sees

| | Every agent | Notes |
|---|---|---|
| **Write** | its working folder (or worktree), the extra folders you gave it (`sb edit jim --also DIR`), its own hive folder, the hive's `research/`, its temp dir | god also writes `board.md` and `tasks.json`. Nothing else, not the hive root, not another agent's folder. |
| **Read** | the rest of the disk, except what is hidden below | reading your project is the point; secrets are hidden, not trusted to the agent's good manners |
| **Read-only, always** | the office's control files: its own `guard.json`, `mcp.json`, `role.json`, `settings.json`, `identity.md`, `hires/`, other agents' folders | every config a CLI loads by itself from its folder is wiped and rewritten at each start; Claude runs with `--setting-sources user --strict-mcp-config` |
| **Hidden: keys** | `~/.ssh`, `~/.gnupg`, `~/.1password`, `~/.password-store`, your real ssh-agent socket | git and SSH go through the office instead (below) |
| **Hidden: cloud logins** | gh (`~/.config/gh`), aws, azure, gcloud, kube, docker (`~/.docker`), npm (`~/.npmrc`), pypi (`~/.pypirc`), netrc, git credentials | `sb hire jim --expose gh` lets one agent read one of them; prefer a connector, which keeps the key |
| **Hidden: sb** | every office's `secrets/` folder (keys, vault, connectors, policy, dictionary), other agents' `mcp.json` (their tokens) | |
| **Hidden: control of the host** | herdr's sockets and folder (they can type into any pane), the Docker sockets (`/var/run/docker.sock`, rootless, Podman, Colima, OrbStack, Docker Desktop, WSL's Docker Desktop folder), WSL interop (`/run/WSL`: it starts Windows programs) | a wrapped CLI gets a narrow herdr socket from its supervisor (list agents, toasts, its own pane) |
| **Hidden by the policy** | folders, deliverables and mailboxes labelled above its clearance | only with a policy; see below |
| **Environment** | the system basics (PATH, HOME, locale, terminal, proxies), its engine's own login variables, Setup → Variables and the API keys of its model's provider | nothing else from your shell; never a vault secret |
| **Network** | the machine's network | the sandbox fences files, not the network (Claude Code's own sandbox has its proxy); `deny_web` in a policy turns the web tools off |
| **Processes** | its own (`--unshare-pid` under bubblewrap) | no reading a runner's or the gateway's environment through `/proc` |

`sb sandbox` shows what this computer's sandbox gives, and `sb access` what
each agent has been given.

### Switches: what can be turned on, by whom

Off unless the *Default* column says otherwise. *God* means the orchestrator
may do it through its tools when that power is on in office settings
(`,` → office settings); a change it makes is logged and applies at once.

| Switch | Default | Who | How | What it gives | What it never gives |
|---|---|---|---|---|---|
| Hire an agent | god asks | god proposes; you approve, or god alone with *Hire without asking* | `hire_request`; dashboard Hires view; `sb hire` | a new agent with the defaults above, in one of the office's project folders | access the god powers below do not allow: such a hire waits for you |
| Start, stop, restart | on | you; god (*Start*) | dashboard, `sb restart`; god's tools | | |
| Edit role, goal, instructions, engine, model, effort | on | you; god (*Edit*) | `sb edit`, edit form; `agent_edit` | | |
| Pause / resume | on | you; god (*Pause*) | `sb pause` | | |
| Fire | off | you; god (*Fire*) | `sb fire`; `f` | folder archived, not deleted | |
| Folders (its cwd, `--also`) | off | you; god (*Folders*) | `sb edit --cwd/--also` | write in those folders | folders outside the office's projects for god: `sb office project add` is yours |
| Permission mode | off | you; god (*Perms*) | `sb edit --permissions` | auto, ask, acceptEdits, never | a way past the sandbox or the guard |
| Docker through the office | off | you; god (*Docker*): `read` or `manage` | `sb access docker read\|manage\|off jim` | its own filtered Docker socket ([Docker](#docker)) | the real socket, privileged containers, host namespaces, mounts outside its folders |
| Git over SSH | off | you; god (*Git*): `read` or `write` to the project's remotes | `sb access git on jim`, `sb access git allow …` | fetch, and push to the refs its rules allow | your keys, main/master, deletes, other repositories (those rules are yours) |
| Raw SSH relay | off | you | `sb access ssh on jim` | signatures for allowed hosts after your approval | key management, agent forwarding, commit signing |
| Office web tools | on for pi, opencode, crush; off for the others | you | `sb access web on jim` | `web_fetch`, `web_search` from the gateway | private, loopback or metadata addresses |
| Connectors | none | you | `sb connectors grant gh jim [--read-only]` | the connector's tools through the gateway | the key |
| Secrets and runners | none | you | `sb secret set … --agent jim`, runners | runs a command you defined with the secret in its environment | the secret's value (outputs are masked) |
| Cloud login | hidden | you | `sb hire jim --expose gh` | that login folder readable | |
| Skills | none | you | `A` in the Agents view | the skill's files | |
| Temps | none | you | an agent's temp quota | short-lived helpers in the same sandbox | more than its own access |
| Clearance | `default_clearance` | you only (`sb policy` refuses inside any agent, god included) | `sb policy clear jim L` | what its level allows | |
| **Sandbox off** | on | you only, Claude Code only, typing the name | `sb edit jim --no-sandbox --confirm jim` | its shell runs like yours | never god's: the orchestrator cannot ask for it. Refused above the lowest policy level |

### Approvals: who answers a permission question

A worker's permission question (Claude Code in `ask` or `acceptEdits`)
goes to you, never only to the orchestrator, and the orchestrator keeps
working meanwhile.

```mermaid
sequenceDiagram
    participant W as worker (Claude Code)
    participant S as sb (MCP permission tool)
    participant Q as your queue<br/>(toast, dashboard Hires, sb jump, phone)
    participant P as worker's pane dialog
    participant G as god (only with approvals = orchestrator)
    W->>S: may I run "git push origin sb/jim/fix"?
    S->>Q: question with the whole command
    S->>P: same question in the pane
    opt sb config set approvals orchestrator
        S->>G: human_permission dialog
    end
    alt you answer in the dashboard
        Q->>S: allow once / always (until restart) / deny + note
        S-->>P: dialog closed
        S-->>G: dialog withdrawn
    else you answer in the pane
        P->>S: answer
        S-->>Q: removed from the queue
    end
    S->>W: the first answer wins, a late second one is refused
    Note over S: logged as permission-answered, with where and by whom
```

The same queue holds the other approvals: hires, the first run of a Docker
image or build, Raw SSH sign-ins, runners that ask, git rules that need you,
and mail held for policy sign-off. Each is answered once (`y` once, `a`
always, `n` no) and logged.

### Office channels: keys stay outside

```mermaid
flowchart LR
    subgraph sbx["agent sandbox"]
        a["agent's tools"]
        sh["ssh shim → sb git-ssh"]
        dk["DOCKER_HOST → its own socket"]
        ce["sb connector-exec (token)"]
    end
    subgraph outside["sb, outside the sandbox"]
        sup["supervisor (sb run)"]
        gw["office gateway"]
        v[("vault, connector keys,<br/>op:// and env: references")]
    end
    a --> ce --> gw
    a -- "runner_run, web_fetch, web_search" --> gw
    sh -- "unix socket, peer-checked" --> sup
    dk -- "unix socket" --> sup
    gw --> v
    gw -- "keys added here" --> api["MCP servers, REST APIs, search"]
    sup -- "your ssh, BatchMode, one command" --> git["git remote"]
    sup -- "filtered Docker API, labels" --> docker["Docker daemon"]
```

- **Connectors** ([Connectors](#connectors)): the gateway checks the grant on
  every message, starts the server with its keys in its own environment
  only, masks every key in every answer (also base64-, URL- and
  JSON-encoded). `--read-only` grants keep an agent to read tools.
- **Secrets and runners** ([Secrets and runners](#secrets-and-runners)): an
  agent asks for a runner by name; it cannot change its command, add
  arguments or read the environment. The runner runs in a sandbox like the
  agent's, output masked and capped.
- **Git over SSH** ([Git over SSH](#git-over-ssh)): only git's own services,
  for a checked repository path, against per-agent `host:repo` rules with
  `read` or `write` and allowed refs, port taken from the remote. `always`
  learns the refs the agent actually pushed (`sb/<agent>/*`), never main or
  master.
- **Docker** ([Docker](#docker)): a filtering
  proxy of the Docker API; objects labelled per office and agent, dangerous
  options refused at create, binds only of the agent's own folders,
  resource defaults, an image allow-list, approvals for new images and
  builds.
- **Raw SSH** ([Raw SSH](#raw-ssh-any-command-any-of-your-keys)): an
  ssh-agent relay that signs only sign-ins to allowed hosts you approved.
- **Web tools**: fetch and search from the gateway; no private, loopback,
  link-local or cloud metadata address, also not after a redirect.

### Policies (sensitivity zones), in short

Without a policy an office has one level and everything above applies.
With one (`sb policy init` or `sb policy import company-policy.yaml`) you
define ordered levels (`public < internal < confidential < restricted`),
give each agent a clearance, and label folders, deliverables, connectors,
secrets, runners and triggers. Only you change it; it lives in the secrets
folder, which no agent reads.

```mermaid
flowchart TB
    pol[("policy: levels, labels,<br/>clearances, dictionary")]
    pol --> start{"agent start"}
    start -- "engine, model, endpoint not allowed at its level,<br/>no OS sandbox above the lowest level,<br/>gateway cannot start" --> refuse(["refused"])
    start --> run["agent runs"]
    run --> hide["sandbox + guard hide what is<br/>labelled above its clearance"]
    run --> llm["model API calls go through<br/>the AI gateway when its level requires it"]
    llm --> pseudo["entities pseudonymized, masked,<br/>generalized or blocked; answers restored"]
    pseudo --> provider["model provider"]
    run --> mailr["mail to a lower-cleared agent:<br/>block · redact · pseudonymize · sign-off · allow"]
    run --> egress["egress: deny_web, deny_connectors,<br/>deny_triggers"]
    in["incoming mail, triggers,<br/>connector results"] --> intake{"intake rule?"} -- "yes" --> review(["held for your review"])
```

| Where | What the policy does |
|---|---|
| Start | refuses an agent whose engine, model or endpoint its level does not allow (zero retention included), that would run without an OS sandbox above the lowest level, or whose folders are labelled above its clearance |
| Sandbox and guard | hide folders, deliverables and mailboxes labelled above its clearance; labels are re-read on every call |
| AI gateway | a loopback proxy in front of the model API: dictionary terms and detected entities are replaced before they leave, put back in the answer; fail closed |
| Connectors, secrets, runners, web, triggers | labelled above the clearance: not configured and refused at runtime; `deny_web`, `deny_connectors`, `deny_triggers` per level |
| Mail | higher to lower: blocked, redacted, pseudonymized (placeholders restored for you) or held for your sign-off |
| Intake | incoming work matching a rule waits for your review before it reaches an agent |
| Prompt | each agent is told its clearance, what is hidden and your zone text; never a dictionary term |

`sb policy explain "text"` is a dry run, `sb policy check` says which agents
would start. The full reference, with the file format and the residual
risks: [Sensitivity zones](#sensitivity-zones-company-ai-policy).

### What this does not protect against

- The network is shared: a sandboxed agent can reach any host your machine
  can, and can send what it can read there. Keep secrets out of what it can
  read (the defaults above), use a policy's egress rules and the AI gateway
  for data that must not leave.
- Reading is broad by design: an agent reads your disk except the hidden
  paths. Put sensitive folders under a policy label, or keep them off this
  machine.
- Engines without hooks have only the OS sandbox, not the tool guard.
- A kernel or sandbox escape, a container escape through Docker, and a
  malicious image or package you let an agent use are out of scope; see the
  risks listed under Docker and [Limits and residual
  risks](#limits-and-residual-risks).
- Sandbox Off means none of this applies to that agent's shell.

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
sb send god "Plan the auth refactor and split it between jim and pam"
sb status                                # roster, herdr state, inbox
sb memory search "how do we sign tokens"   # semantic with mempalace, else keywords
sb memory status                         # which mode, and why
sb connectors catalog                    # presets: GitHub, GitLab, Linear, Slack, Notion, Sentry, Postgres, REST APIs…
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
once run **Office: apply the sb update** (or `sb update`): idle agents restart
with their session resumed, old gateways and dashboards reload, busy agents
update at their next start. The sidebar marks an agent still on an old sb.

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
one is refused. The log (`permission-answered`) says where each was
answered and by whom. The orchestrator keeps working meanwhile. `sb config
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
do. Steps in Spanish: [docs/MOVIL.es.md](docs/MOVIL.es.md).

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
every agent with a worktree: commits ahead of and behind its base, lines
added and deleted, files, what is not committed yet, god's merge request, the
pull request's CI state, conflicts with other agents. Enter opens its files,
Enter again a file's diff (side by side when the window is 140 columns or
wider; `s` switches). In a diff, ↑↓ move, space marks a range, `c` writes a
comment on it, `R` sends every comment to the agent as one hive message
(file:line, the quoted lines, your comment), or as a note into its current
turn when it is working and the review is short. `m` merges, `p` opens a
pull request, `t` only tests the merged result, `X` declines god's request,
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
`--pr` pushes the branch to the base's remote and runs `gh pr create`,
title and body from the agent's `PR.md` (first line the title) or drafted
from its commits; sb then polls `gh pr checks` every minute and shows
✓/✗/◷ CI on the agent's row. After a landed merge the cards for that branch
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

## Manage it from herdr's UI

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
| `orchestrator` | workspace | Starts or resumes the office's god; a toast if it already runs |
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

### Office: manage (and Office: dashboard)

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
| 1 Agents | roster: avatar, name (★ god), role, engine, state pill (`working`, `idle`, `blocked`, `approval` (a permission request waits for you), `HALTED` by you, `breaker`, `limited`, `crashed` (its CLI keeps exiting), `offline`), what it does now (`▸ Bash go test · 2m13s`), cost today, unread; the selected agent's detail: portrait, goal, worktree branch, sandbox, cost, what it said, its last mail each way, recent activity, buttons. `v` swaps the list for a graph: each agent a node (name, state, task; the orchestrator in the middle, you when you wrote), an edge for the mail between two of them with arrows and counts each way, and the selected agent's mail beside | Enter focus its pane · m message · t steer mid-turn · h halt/unhalt · r restart (resumed) · i inbox · f fire · v graph (arrows or a click select, Esc back) |
| 2 Activity | every agent's turns, tool calls, refusals and mail, newest first | Enter focus that agent · m message it |
| 3 Conversations | hive mail threads (waiting / answered / note, ● unread by you) and the selected thread as message bubbles, with a reply box. Opening one marks it read | Enter read · r reply as you · n new (to an agent or everyone) · u next unread · M mark all read · ← back |
| 4 Tasks | `tasks.json` as a board: To do, Doing, Blocked, Done (one column at a time in a narrow window). A card that waits for your answer says so | ←→ column · ↑↓ card · Enter open · n new · e edit · w assign · `<` `>` or drag move · t move to a status · d cancel · R replace · r answer its question · / search title, who, status · f filter by status · Esc clears |
| 5 Deliverables | files under `research/`, newest first, with a preview: Markdown and HTML as formatted text, images as pixels | → focus the preview: ↑↓ line cursor · space marks a range · c comments the lines · R sends all comments on the file to its author as one message (the file path, the lines and the quoted text; for rendered Markdown or HTML it says the line numbers are matched back to the source) · A ask its author about the file (chat opens with the path cited; the author is the agent whose folder it is in, else the orchestrator) · Enter open (a pager pane beside; `.html`, `.pdf`, images with the desktop app) · o desktop app · d folder · / search the path and the text of text files (first MiB; ¶ marks a text-only match, the preview jumps to the first matching line) · f filter by type · F by folder (an agent's, or research) · v order (newest, name, size) · Esc clears · H git history of the file (when its folder is in a git repository): commits with date, author and message, ↑↓ Enter shows that version in the preview |
| 6 Hires | **Approvals** on top: the workers' permission requests waiting for you (oldest first; the same requests the worker's pane, and with `approvals orchestrator` the orchestrator's `human_permission` dialog, ask: the first answer wins), then the waiting hire requests. The badge counts both; the Agents view shows a `⚑ N approval(s) waiting` line and the agent's pill reads `approval` | l allow the oldest once · L always allow (the rules Claude Code suggested, for that agent's session) · d deny (with a note for the agent) · v the whole request · y approve · n reject (reason) · e edit role, engine, folder, worktree · Y approve all |
| 7 Cost / Limits | the plans' 5-hour and weekly usage windows; spend today and in total per agent, breaker and limit state | Enter go to the agent · h halt |
| 8 Memory | the shared memory with a search box. With the box empty it opens on **Top**: the concepts the office knows most about (names that recur across agents' `memory.md`, what they remembered and `research/`) and the memories that tie the most of them together, pinned ones first. **Map** is the same knowledge as a graph: concepts linked when they share a note (braille lines), agents (◆) and documents (▪) beside what they mention, the picked concept's links and who knows it in a card. **Newest** is the newest remembered items. A search lists its results; each shows its day, agent and source (a remembered item or the file it came from), and a badge says `[semantic]` (MemPalace) or `[keyword]` (full text, with why); on the map the concepts it names turn green | / search · Enter read · v Top / Map / Newest · on the map ←→↑↓ pick a concept (or click it), Enter its notes and related concepts · n remember something |
| 9 Connectors | installed connectors with their state (ready, needs secret, reachable, failing) and grants, the selected one's details (secrets masked); v switches to the preset catalog | n add · e edit · g grants · t test · d remove · Enter details · v catalog |
| 0 Skills | office and bundled skills, who gets each, the selected SKILL.md | n add · e agents · d remove · Enter read |
| S Schedules | what runs when: next run, rule, who gets it; the selected one in full, and the temps at work. `v` switches to the Triggers section: each trigger, its last result, the history | n new · e edit · p pause/resume · r run now · d remove · Enter details · v triggers (there: n new · p on/off · t test · d remove) |
| V Secrets | the vault in four sections (v or ←→ switch, / searches each): **Secrets** (state `set` / `NO VALUE` / reference, who may use it, the runners that use it; never a value), **Runners** (on/off, usable or why not, approval, secrets, last run), **Requests** (runs and proposals waiting for you, with what changed since your last yes, then the vault's history from the office log) and **Grants** (what you approved, per agent and runner, current or stale). The badge counts what waits for you, else secrets with no value | Secrets: n add · e edit (name, note, agents) · r new value · w who (tick agents) · t test (resolves? how long; never the value) · u used by · y copy the name · R rename · D copy to another office · I import a .env · d remove. Runners: n add · e edit · r run now · A run as an agent · p switch off/on · m approval · s secrets (tick them) · h history · R rename · C duplicate · d remove. Requests: y approve (a proposal: review and add) · a always · n decline · e edit a proposal and add it. Grants: d revoke · D all of the agent · r all for the runner. Anywhere: L lock every runner · X export the metadata · F the secret folder |

| S Schedules | what runs when: next run, rule, who gets it; the selected one in full, and the temps at work | n new · e edit · p pause/resume · r run now · d remove · Enter details |
| C Changes | agents working in a worktree: commits ahead/behind, lines, files, uncommitted, god's merge request, PR CI, conflicts, turn checkpoints; then a file list and a colored diff, side by side when wide | Enter files / diff · in a diff ↑↓ space mark · c comment · R send the review · s split · n N file · m merge · p PR · t test · X decline · u setup · K checkpoints |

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

**Deliverable links.** Agents print each file they hand you as
`http://sb.localhost/<office>/research/...` (or `.../agents/<id>/...`), the
path from the office's hive. `sb://<office>/...` links are understood too; in
WSL, `sb links install` registers `sb://` with Windows for your user (no
administrator), so one pasted in Win+R or a browser opens the office. Ctrl+click it in the agent's pane and this view
opens on Deliverables with that file selected and previewed. herdr makes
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

### Agent panes never drop to a shell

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

- Sidebar tokens on each agent's pane: `$sb_role`, `$sb_inbox` (unread
  mail), `$sb_task` (its oldest unanswered request), `$sb_sandbox`,
  `$sb_cost` (its spend today) and `$sb_limit` (`halted`, or
  `limited→15:00`), and `$sb_doing` (what it is doing now, set while the
  dashboard runs). The plugin's agent view sorts agents with mail first.
- Toasts: mail written to `human` or flagged `needs_human` (it also lands in
  `hive/human/inbox`, read with the `inbox` action or `sb inbox human`), a
  stalled office, a worker's permission request (answer it in the dashboard's
  Hires view or in the worker's pane) and a crash loop.
- The sidebar line says `⚑ waits for your approval` on a worker with a
  permission request, `⚑ N approval(s) waiting` on the orchestrator, and
  `✖ crashed` on an agent whose CLI keeps exiting.
- herdr's own agent states (idle, working, blocked, done) and notifications.

### Sidebar order

The "Office" sidebar view lists the agents in their Alt+1..9 order, the
same order as herdr's compact sidebar, so the numbers stay put when mail
arrives. `sb sidebar inbox` puts the agents with the most unread mail
first instead; `sb sidebar number` goes back; `sb sidebar` says which.

### Direct shortcuts (no prefix)

Like Omarchy's Super+key, but on Alt (the OS and Windows Terminal keep
Super; Alt+Space, Alt+Enter and Claude Code's Alt+P / Alt+T are left
alone). `sb keys install` writes them into `~/.config/herdr/config.toml`
as one marked block (`# >>> scranton-branch keys >>>` … `# <<<`), after a
timestamped backup (`config.toml.bak-YYYYMMDD-HHMMSS`), then runs `herdr
config check`, puts the backup back if it fails, and reloads the running
server (`herdr server reload-config`; a client attached with
`--remote-keybindings` needs a detach and reattach). New plugin actions
need no reload: herdr rereads the manifest. `sb keys uninstall`
removes the block, `sb keys` lists them, Alt+K shows them in herdr. Alt+1..9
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
| Alt+m | message the focused agent |
| Alt+g | message the orchestrator (god) |
| Alt+s | steer the focused agent mid-turn |
| Alt+h | halt / unhalt the focused agent |
| Alt+i | inbox (focused agent, or yours) |
| Alt+a | hire an agent |
| Alt+e | edit the focused agent (or pick one) |
| Alt+u | open / switch office |
| Alt+q | manage popup (same views as the dashboard) |

### The quick menu (Alt+: / Alt+>)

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

### Prefix keys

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
rows = [["state_icon", "agent", "$sb_inbox", "$sb_cost"], ["$sb_role", "$sb_limit", "$sb_task"]]
```

`stop-all` has no key on purpose: run it from the palette.

## Connectors

MCP servers and REST APIs for the agents, as in Scranton Branch
(`mcpCatalog.ts`, `mcpGateway.ts`, `integrationBroker.ts`, `envVault.ts`).
Agents use a connector's tools; they never see its keys.

```sh
sb connectors catalog                          # presets and what each needs (* = secret)
sb connectors add gh --preset github --agent jim          # missing values are asked for (no echo)
sb connectors add lin --preset linear --set Authorization=op://Dev/Linear/key
sb connectors add gl --preset gitlab --agent jim --set GITLAB_API_URL=https://gitlab.example.com/api/v4
sb connectors add gla --preset gitlab-api --agent jim     # GitLab's REST API through the broker
sb connectors add db --preset postgres --set DATABASE_URI=env:STAGING_DB_URL
sb connectors add api --rest https://api.example.com/v1 --token op://Dev/api/key --method POST --host uploads.example.com
sb connectors add my --secret API_KEY=... --env REGION=eu -- npx -y some-mcp-server
sb connectors grant gh pam · revoke gh jim · edit gh --set KEY=VALUE
sb connectors grant gh pam --read-only         # pam may look, not change (--read-write undoes it)
sb connectors test gh · show gh · list · log · remove gh
```

- **Secrets** are a literal (kept 0600 under
  `~/.local/state/scranton-branch-herdr/secrets/<office>/`, a folder every
  agent's sandbox and guard hide), `env:NAME` (read where the gateway runs)
  or a 1Password reference `op://vault/item/field` (`op read` when used,
  never stored). Values that look like keys (`*_TOKEN`, `ghp_…`,
  `Bearer …`, `postgres://u:p@…`) are treated as secrets. Every output
  (lists, tests, the gateway's answers and log) masks them, also base64-,
  URL- and JSON-encoded.
- **Gateway.** A connector with a key runs behind the office's gateway
  (`sb mcp-gateway`, started by sb outside every sandbox, a unix socket
  under the state folder). The agent's MCP config (Claude, Codex, Gemini)
  names `sb connector-exec <id>`, a stdio bridge that presents the agent's
  own token (0600, readable only by that agent). The gateway checks the
  grant on every connection and every message (a revoke ends an open
  session), starts the stdio server with its keys in the
  server's environment only, or calls the remote MCP server with the auth
  headers added (JSON or SSE answers, session kept). A keyless stdio
  server still runs as the agent's child; a keyless remote one is named by
  URL. Firing an agent deletes its token. If the gateway dies, the bridge
  starts it again and the agent's session goes on; a call that was under way
  gets an error.
- **Read-only grants.** `sb connectors grant <id> <agent|*> --read-only`
  (`connectionAccess.ts`): the agent's tool list shows only the tools that
  look, and a call to any other is refused before it reaches the server. A
  tool counts as read-only when its server says so (`readOnlyHint`) or its
  name does (`get_`, `list_`, `search_`…); anything else counts as a write.
  On a REST connector only reads go through, whatever methods it allows. The
  gateway reads the level on every call, so a change holds at once. A
  new grant is read-only, as in the app, until you give `--read-write` (also
  on `add`, or with Grants in the TUI). Grants made before this keep their
  level. A keyless
  stdio server runs inside the agent's own sandbox, so there the filter
  steers the agent rather than fencing it.
- **REST broker.** REST connectors reach the agents as one MCP server,
  `sb-integrations`: `integration_list` and
  `integration_request(integration, method, path, body, headers)`. sb adds
  the credential (bearer, a header, basic, GitHub); the path stays under
  the base URL (a full URL only to a host the connector lists); reads only
  unless the connector allows more methods (GraphQL queries and search
  POSTs count as reads); redirects are not followed; answers are capped at
  256 KB and masked; the log keeps who, what, method, path and status.
- **Test** starts the server (or calls the API) with its keys in sb's own
  process and saves the result: the list shows reachable or failing. A
  server whose preset knows its API (GitHub, GitLab, Slack, Notion, Sentry)
  must also pass one read-only call to it (`/user`, `auth.test`…), made
  with the server's own runtime and environment (`node` for an npx server),
  so a server that lists its tools but cannot reach its API (a token
  refused, a CA it does not trust) fails. A certificate failure, here or in
  the broker, says so and points at the CA bundle.
- **Changed settings.** `sb connectors edit` (a new env value or header),
  a secret's reference and the CA bundle reach running agents without a
  restart: the gateway ends an idle connection whose server settings
  changed, and the bridge connects again on the agent's next call and
  replays the handshake, so that call gets a server started with the new
  settings. A grant change restarts nothing. Keyless servers an agent runs
  itself, and connectors added or removed, need the agent's restart.
- **CA bundle** (a corporate or private CA, a TLS-inspecting proxy). One
  setting instead of a variable per connector and per runtime:

  ```sh
  sb config set ca_bundle ~/corp-ca.pem            # this office
  sb config set ca_bundle ~/corp-ca.pem --global   # every office without its own
  sb config get ca_bundle · sb config unset ca_bundle [--global]
  ```

  The PEM is checked (certificates only, never a private key) and copied
  under the state folder, so set it again after the file changes. Connector
  servers, triggers (`gh`, `glab`) and every agent's processes get
  `NODE_EXTRA_CA_CERTS` (the bundle), `NODE_USE_SYSTEM_CA=1`, and
  `SSL_CERT_FILE`, `REQUESTS_CA_BUNDLE`, `CURL_CA_BUNDLE` and
  `GIT_SSL_CAINFO` pointing at the system's roots plus the bundle (those
  replace the system's roots rather than add to them). sb's own clients (the
  REST broker, remote MCP servers, Linear, Slack, the AI gateway) trust it
  too. These come after what the gateway inherited from your shell, and a
  connector's own env still wins. Without a bundle, connector servers still
  get `NODE_USE_SYSTEM_CA=1` and `UV_NATIVE_TLS=1`: Node (≥ 22.15 / 23.8)
  and uv then trust the system's store, where a corporate CA is usually
  installed already, which neither does by default. On macOS, Go tools
  (`gh`, `glab`) read the Keychain, not `SSL_CERT_FILE`: add the CA there
  for them.

## Secrets and runners

The environment vault of Scranton Branch (`envVault.ts`): agents can USE a
secret but never SEE it. A secret is a value you type once (stored 0600 in
`secrets/<office>/vault-values.json`, a folder every sandbox hides), a
1Password reference `op://vault/item/field` (read with `op` when used,
never stored) or `env:NAME`, a variable of the environment sb runs in (read
when used, never stored). It is never shown again (lists say `set · last changed …`),
and it never goes in an agent's environment, files, prompt or output.

A **runner** is a command you define (tests against a database, a
migration, a deploy) with the secrets it gets. An agent asks for it by name
with sb's MCP tool `runner_run {name}`; it cannot change the command, add
arguments or read the environment. The office's gateway runs it in the
agent's own folder, inside a sandbox like the agent's (bubblewrap or
Seatbelt: it writes only where the agent may, and every office's secrets,
your keys and cloud logins and herdr's sockets are hidden), with the
secrets in that process's environment only. The output comes back with
every secret masked (raw, base64, URL- and JSON-encoded), capped at 200 KB,
and the run is logged in Activity (who, which, exit code, duration; never a
value).

```sh
sb secret set STRIPE_KEY [--agent jim]...      # the value from stdin, never argv (no echo on a terminal)
sb secret set DATABASE_URL --op                # stdin: op://Dev/db/url
sb secret set CI_TOKEN --env                   # stdin: CI_TOKEN (read from sb's environment)
sb secret list · test NAME · rename OLD NEW · rm NAME
sb secret import .env [--agent jim] [--replace] # every NAME=value; the file stays, delete it yourself
sb secret export vault.json                    # names, kinds, references, runners: never a value
sb runner add deploy --secret STRIPE_KEY [--approval always|on-change|never] [--timeout 600] -- ./deploy.sh
sb runner list · rm NAME · run NAME [--agent jim]
sb runner off|on NAME · rename OLD NEW · lock · unlock
sb runner asks · approve ID [--always] · deny ID
sb runner grants · revoke [--agent jim] [--runner deploy]
```

All of it is in the dashboard's **Secrets** view (`V`, or Setup → Secrets &
runners, or **Open Secrets** in the quick menu): see the table above. A
switched-off runner, or every runner while they are locked (`L`), does not
run for anyone, you included; what was approved stays for when it is back
on. Renaming a secret moves its value and the runners that use it follow
(which asks you again: their command now gets another variable); renaming a
runner keeps what you approved. A test says only whether a secret resolves
and how long it is. Copying a secret to another office (`D`) copies its
value or reference into that office's vault. The export and the history
never hold a value.

- **Approval.** `on-change` (the default) asks you again whenever the
  agent's folder changed since you last allowed it: a fingerprint of every
  file's path, size, mtime, ctime and inode (no agent can set a ctime back;
  inside `.git` only config, hooks, info and HEAD count, and no git runs on
  the agent's repository). `always` asks every time, `never` never.
  The question shows up as a herdr toast and in the Secrets view's Requests
  (`WAITING …`, with the command, the start of the script it runs and what
  changed since your last yes):
  `y` runs it, `a` allows it for that agent until the runner changes, `n`
  declines. The agent's call waits 45 s for you; after that it is told the
  answer will come to its inbox, and calls again.
- **Proposals.** When a task needs a secret no runner provides, an agent
  calls `runner_propose {name, command, secrets_needed, why}`. Nothing
  changes until you review it in the Secrets view's Requests: edit the
  command, the secrets or the approval, and type the value of any secret
  that does not exist yet (masked; the agent hears only yes or no). From the
  shell: `sb runner asks`, `sb secret set` the missing ones, then
  `sb runner approve ID`.
- **Scope.** `--agent` limits a secret to some agents: their runners may use
  it, the others' may not. `runner_list` shows an agent the runners and the
  secret names it may use, never a value.
- **Run now** (`r` in Runners) and `sb runner run NAME` run it for you, in
  the office's project folder, without a sandbox; `A` (or `--agent jim`)
  runs it as jim would, in jim's folder and sandbox. The output shows
  masked.
- **No agent-environment mode.** A secret never goes in an agent's own
  environment (an agent could print it): use a plain variable (Setup →
  Variables) for what is not secret.

## Office access: Git over SSH, Docker, web tools, default models

### Git over SSH

**Git over SSH through the office** (off by default; per agent: *Git over SSH
through the office* in its edit form, or `sb access git on jim`). It binds SSH
to git: the agent's git runs `sb git-ssh` as its ssh (`GIT_SSH_COMMAND`,
`GIT_SSH_VARIANT=ssh`, and an `ssh` shim first in its `PATH`: Claude Code's
native sandbox replaces `GIT_SSH_COMMAND` in its shell with its own
`ssh -o ProxyCommand=…`, which then runs the shim; its proxy options are
dropped, the office makes the connection), which talks over a unix socket (in the run folder,
like the other gateways, peer-checked) to the agent's supervisor outside the
sandbox. The supervisor accepts only git's own services
(`git-upload-pack`, `git-upload-archive`, `git-receive-pack`,
`git-lfs-authenticate`, `git-lfs-transfer`) for a checked repository path (no
`..`, no shell characters, no option-looking arguments), checks the agent's
rules, and then runs your real `ssh` for that one command: an argument list,
no shell, `BatchMode=yes`, no agent or port forwarding, no tty, with your own
`~/.ssh` config, keys and ssh-agent. The agent never gets `SSH_AUTH_SOCK`
(`~/.ssh` and your real agent socket are hidden from it as before).

Rules are per agent: `host:repo-glob` and `read` or `write`.

```
sb access git on jim
sb access git rules jim
sb access git allow jim github.com:org/proj write --refs 'sb/jim/*'
sb access git allow jim gitlab.example.org:team/* read
sb access git deny jim github.com:org/proj
```

- `read` is fetch, clone, archive and LFS download; `write` adds push and LFS
  upload. `*` stays inside one path level (`team/*` is `team/proj`, not
  `team/a/b`), `**` crosses levels. Another port: `--port N`; without it,
  `allow` takes the port of the agent's project remote for that host and
  repository (`ssh://git@host:7999/...` gives `port=7999`), else 22, and
  says so when a rule for the same repository is on another port. A
  refusal says when the only rule for the repository is on another port.
- `deny` removes the one rule named: with rules for the repository on
  several ports it asks for `--port N` (a line pasted from `rules`, with
  `port=N`, works too). It never switches git over SSH off, even when no
  rule is left: each request is then asked (`sb access git off jim`
  switches it off).
- Switching it on gives an agent with no rules read rules for its
  project's remotes as they are then, kept with the office's rules (`sb
  access git rules jim` shows them). They are never read again from the
  project's git config, which the agent can edit: a remote it adds there
  opens nothing. Writing always needs a rule.
- A repository with no rule is refused with the exact `sb access git allow`
  line in the agent's stderr, and you get a toast and a request in the
  Secrets view (`y` once, `a` always = a rule for exactly that repository,
  `n` no); the agent runs the git command again after you answer. For a
  push, *always* is not a rule for any branch: git sends its refs only once
  connected, so the push it lets through leaves a write rule limited to the
  branches it updates (`sb/<agent>/…` as `sb/<agent>/*`, a tag by its full
  ref), added to that repository's write rule if there is one. `main` and
  `master` never go in it (they stay protected; `--allow-default-branch` is
  yours to give), and a push to another branch later asks again.
- Pushes: the supervisor reads the ref update commands git sends before the
  pack and the ref advertisement the server sent. `--refs 'sb/<agent>/*'`
  limits the refs (branch globs, or full `refs/...` globs; `<agent>` is the
  agent's name); `main` and `master` are protected unless
  `--allow-default-branch`; deleting a ref needs `--allow-delete`. A push
  whose old ids are not the advertised ones, a signed push (`push-cert`) or
  anything unreadable is refused. Every call (agent, host, repository,
  service, allowed or why not) and every push (refs) is in the office log.
- The same rules are in the edit form's *Git rules* box, one rule per line:
  `github.com:org/proj write refs=sb/<agent>/* +delete`.

What it protects: your key never enters the sandbox, an agent cannot get a
shell or any other command on a server (only git services), it can only touch
the repositories you listed, and pushes only to the refs you listed. What it
does not: whatever the server lets that repository's key do (a forced push to
an allowed ref cannot be told from a normal one before the pack arrives, so
use `--refs` and the server's branch protection; hooks and CI on the server
run what is pushed), https remotes (git's credential helper is separate and
not covered here: agents have no credentials unless you give them), and the
LFS data transfer itself, which goes over https with a token the server hands
back to the agent.
Claude Code agents: on Linux its sandbox can only allow all unix sockets, so
`allowAllUnixSockets` is set for an agent with git over SSH on.

### Raw SSH (any command, any of your keys)

**Raw SSH through the office** (off by default, and not the one to prefer; per
agent: *Raw SSH through the office* in its edit form, or
`sb access ssh on jim`; ignored for an agent with git over SSH on). The agent's supervisor
serves it an ssh-agent socket as `SSH_AUTH_SOCK`; `git push`/`pull` over SSH
work inside the sandbox, and the keys stay with your own ssh-agent outside
it (the real socket is hidden from the agent). The relay lists your public
keys and signs only:

- a sign-in to an allowed host (`github.com` by default;
  `sb access ssh-hosts github.com,gitlab.example.org`). The host comes from
  OpenSSH's session binding (OpenSSH 8.9+), checked against the server's
  signature and the host's known keys (your `~/.ssh/known_hosts`, plus
  GitHub's published keys); an older ssh, agent forwarding, git commit
  signing and any other use are refused;
- after you approve that agent for that host: a herdr toast and a request
  in the Secrets view (`y` once, `a` always, `n` no), or
  `sb runner approve ID [--always]`. `sb access grants` lists them,
  `sb access revoke jim [host]` takes them back.

Adding, removing or locking keys is never relayed, and only the agent's own
processes may use its socket. Every signature (agent, host, key fingerprint,
allowed or why not) is in the office log. Claude Code agents: on Linux its
sandbox can only allow all unix sockets (`allowAllUnixSockets`), so that is
set for an agent with SSH on; its network proxy may still keep plain `ssh`
from reaching port 22 (then use HTTPS remotes or a bwrap engine).

### Docker

**Docker through the office** (off by default; per agent: *Docker through
the office* in its edit form, or `sb access docker read|manage|off jim`).
The Docker socket is root on the host, so no sandboxed agent ever sees it:
`/var/run/docker.sock`, rootless, Podman, Colima, OrbStack and Docker
Desktop sockets (and your own `DOCKER_HOST`) are hidden from every agent,
whatever its switch. An agent switched on gets its own socket instead, served
by its supervisor as `DOCKER_HOST` (with `DOCKER_BUILDKIT=0` and a
`DOCKER_CONFIG` of its own): a filtering proxy of the Docker API that
forwards to your daemon only what its mode allows.

- **read**: ping, version, info, the image list and image inspect, events,
  and list, inspect, logs, stats and top of its own containers, volumes and
  networks.
- **manage**: also create, start, stop, restart, kill, pause, rm, attach,
  wait, exec, cp, build and pull, and volumes and networks of its own.
- Every container, volume, network and built image gets the labels
  `sb.office=<office>` and `sb.agent=<agent>`. Lists are filtered to them;
  any call on an object without them is refused (names are resolved by an
  inspect first, then the call goes on by id). A named volume a container
  mounts that does not exist yet is made with its labels.
- Refused at create, with the reason: `--privileged`, `--cap-add`,
  `--device`, device cgroup rules, `--gpus` (unless
  `sb access docker gpu on`), any security option but `no-new-privileges`
  (so no `seccomp`/`apparmor=unconfined`), `--pid`/`--ipc`/`--uts`/
  `--userns`/`--cgroupns host`, `--network host`, another agent's or your
  containers' namespaces or networks, sysctls, a cgroup parent, unmasked
  `/proc` paths, other runtimes, and binds or mounts of anything outside
  the agent's folders (its working folder or worktree, the folders added to
  it, its hive folder read-only). Symlinks are resolved and the real path
  is what gets mounted; sockets, devices, `/`, `/proc`, `/sys`, `/dev`,
  `/etc`, `/run`, the home folder, `~/.ssh` and the other key and cloud
  login folders, the office's secret folder and sb's sockets are never
  mounted. A read-write bind of a folder gets its `.claude` laid over
  read-only. Binds are checked again at every start (a folder swapped for a
  link since the create is refused). Volumes with driver options and
  non-bridge networks are refused too (they reach the host).
- Containers that set no limits get the office's defaults: 2 GB of memory,
  2 CPUs, 512 processes (`sb access docker limits --memory 4g --cpus 4
  --pids 1024`). `sb access docker images 'python:*,docker.io/library/*'`
  keeps runs and pulls to an allow-list (`any` to lift it).
- Builds: from the context the CLI sends (a tar of the agent's folder);
  remote contexts, BuildKit sessions and builds on the host network are
  refused; a tag may not move a name an image of someone else has.
  `docker import`, `load`, `commit`, `update`, swarm, plugins, secrets and
  every endpoint not named here are refused.
- Approvals (`sb access docker approval none|first|every`, `first` by
  default): the first run of each image and the first build ask you, as
  runners and SSH do (a toast, the Secrets view's Requests: `y` once, `a`
  always, `n` no); `every` asks for each create and each build. `sb access
  grants` lists them (also in the Secrets view's Grants), `sb access docker
  revoke jim [image|build]` takes them back.
- Every call (agent, method, path, object, allowed or why not) is in the
  office log; only the agent's own processes may use its socket.
- `sb access docker prune jim` removes its labelled containers, networks,
  volumes and images; firing an agent with Docker on offers it
  (`sb fire jim --prune-docker` in the CLI).

What stays risky: a container shares the host's kernel, so a kernel exploit
from inside one is a way out (rootless Docker or gVisor narrow it); with a
rootful daemon a container's root can leave set-uid files in a folder it
mounts read-write (run rootless Docker, or mount read-only); there is a short
race between the check of a bind's path and the daemon's mount if the agent
swaps a folder under its own working folder for a link at that moment;
restart policies start containers again without the proxy; images, `RUN`
steps, `ADD` of a URL and published ports reach the network (`-p 8080:80`
listens on every interface unless given `127.0.0.1:`); the limits are per
container, so many containers can still exhaust memory, disk or the
daemon; an image you allow can be malicious. A daemon over TCP (the Docker
Desktop "expose on tcp://localhost:2375" setting) cannot be hidden by a
file rule: leave it off.

### Office web tools, default and local models

**Office web tools** (`web_fetch {url}`, `web_search {query}`): run by the
office's gateway, outside the sandbox. On by default for engines without
web tools of their own (pi, opencode, crush), off for the others unless you
turn them on (*Office web tools* in the edit form, or
`sb access web on jim`). `web_fetch` reads one public page as text (http and
https only, 4 MB read, 100 KB of text, 20 s); it never connects to a
private, loopback, link-local or cloud metadata address, also not after a
redirect or a DNS answer that changes, and uses no proxy. `web_search` needs
a backend: `sb access search brave --secret BRAVE_API_KEY` (or `tavily`;
the key is a vault secret, `sb secret set`), or
`sb access search searxng --url http://127.0.0.1:8888`. Every fetch (URL
without its query, status, size) and search is in the gateway log.
`sb access` shows all of it per agent.

**Default model and effort per kind of agent**: in Setup → office settings
(*Default model, god / hires / temps*) or
`sb office settings --hire "claude=sonnet/medium, codex=gpt-6-terra/high" --temp "claude=haiku/low"`.
`engine=model/effort`, per engine; applied when an agent is created without
its own model or effort, never to one that exists.

**Local models** (pi, opencode, codex): the model picker lists what a local
Ollama (`127.0.0.1:11434`), LM Studio (`:1234`) or vLLM (`:8000`) serves, as
`ollama/qwen3:30b`. Picking one writes that server into the agent's own
engine config only (pi `models.json`, opencode `OPENCODE_CONFIG`, codex
`-c model_providers…`). The sandbox shares the machine's network, so it
reaches the local server as is. Other ports: `SB_OLLAMA_URL`,
`SB_LMSTUDIO_URL`, `SB_VLLM_URL`.

## Sensitivity zones (company AI policy)

Turn a company AI policy into enforcement. A policy defines ordered
confidentiality **levels** (names are yours: `public < internal <
confidential < restricted`), what each level allows, and every agent gets a
**clearance**. Things (folders, connectors, secrets, runners, deliverables)
carry a **label**. Nothing changes in an office until it has a policy
(`sb policy init` or `sb policy import FILE`), and the policy, its dictionary
and the mapping of the gateway live in the office's secrets folder, which no
agent can read. Only you change any of it: `sb policy …` refuses to run from
an agent's environment (`SB_AGENT` set), god included.

```sh
sb policy init                      # the template (or your user default, or --from FILE)
sb policy import company-policy.yaml --dry-run   # the diff first, and the agents it would stop (flags go anywhere)
sb policy import company-policy.yaml             # versioned (v1, v2…), diff shown, logged, then the agents refused at their next start
sb policy clear ann confidential    # clearance (also: sb edit ann --clearance L, sb hire … --clearance L, the edit form)
sb policy label path '~/work/finance/**' restricted
sb policy label connector crm confidential
sb policy check                     # would each agent start under the policy now?
sb policy endpoint ann https://llm.internal.example/v1   # where ann's model API is, when sb cannot see it (auto: read it again)
sb policy signoff                   # mail held for you (approve [--edit FILE] / reject --reason)
sb policy intake add from connector when label>=confidential   # hold incoming work for your review (see Intake review)
sb policy explain "text to check"   # dry run: entities, what each level does, which rules hold it
sb policy gateway                   # AI gateway state per agent
sb policy default company.yaml      # user-level default: the template for new offices
```

The Setup view has a **Sensitivity zones** row (and the `Office: sensitivity
zones` action, in the quick menu): agents with their clearance, levels, labels, mail held
for sign-off, gateway stats, audit. The Agents view shows each agent's
clearance as a pill (`◆confid ⛨`: the AI gateway is up; `⛨✗`: required and
down).

### The policy file (YAML or JSON)

```yaml
name: ACME AI policy
default_clearance: public      # an agent with none set
default_label: internal        # what is not labelled
levels:                        # lowest first
  - name: public
  - name: internal
    mail_down: redact          # a message to an agent cleared lower: block | redact | pseudonymize | signoff | allow
    prompt: |                  # your words in the agent's prompt for this zone
      Internal only. Never post it outside the company.
  - name: confidential
    mail_down: signoff
    gateway:
      required: true           # AI gateway on: entity -> pseudonymize | mask | generalize | block | allow
      actions: {email: pseudonymize, phone: pseudonymize, person: pseudonymize,
                iban: mask, card: block, national_id: mask, ip: generalize, secret: block}
      allow: [support@acme.com, acme.com]    # public values left alone
    egress: {deny_web: true, deny_triggers: true}   # also deny_connectors
    retention: {audit_days: 365, mail_days: 90}     # applied by `sb policy prune`
  - name: restricted
    require_zero_retention: true
    providers:                 # where an agent cleared here may run (empty: anywhere)
      - {engine: claude, models: ["claude-*"], endpoint: "https://*.corp.example/*", zero_retention: true}
      - {endpoint: local, zero_retention: true}     # default | local | any | a URL pattern
      - {engine: pi, endpoint: "https://llm.internal.example/*", gateway_exempt: true}   # on-prem: no AI gateway
    gateway: {required: true, default: pseudonymize}
labels:
  paths: [{glob: "~/work/finance/**", level: restricted}]   # ** crosses folders; links resolve
  deliverables: [{glob: "q3-*", level: confidential}]       # under research/
  connectors: {crm: confidential}
  triggers: {jira: internal}      # labels for triggers (intake rules read them)
  secrets: {DB_PASS: restricted}
  runners: {deploy: confidential}
intake:                        # incoming work held for your review: from X [to Y] [when Z]
  - {from: connector, when: "label>=confidential"}
  - {from: trigger:jira, to: god, when: detected}
dictionary:                    # what the company calls sensitive (never shown to agents)
  customers: [Acme Corp, "Globex, Inc."]
  projects: [Project Falcon]
  people: [Dwight Schrute]
  terms: [{value: SAP FI, aliases: [sapfi], entity: system}]
  regexes: [{name: ticket, pattern: 'INFOSEC-\d+'}]
```

`sb policy import` reads YAML (a deliberate subset: block maps and lists, flow
`[a, b]`/`{k: v}` (also over several lines), quoted strings, `|`/`>` blocks, comments; anchors and
tags are errors) or JSON, validates everything (unknown fields and levels,
bad regexes, bad actions are errors), shows the diff, stores the new version
and logs it (paths only, never values). Agents that already started get a mail
with their new policy prompt when their zone's text changes. `import`
(and `--dry-run`) and `clear` then run the same check as `sb policy check` and list
the agents that would be refused at their next start, marking those running now;
flags can go before or after the file, and `-h`/`--help` shows the usage.

### What is enforced, where

| Point | Behaviour |
|---|---|
| **Start** (`Prepare`, also every supervisor restart) | refuses an agent whose engine/model/endpoint is not allowed at its level (zero retention included), that would run without an OS sandbox above the lowest level, whose folders are labelled above its clearance, or whose gateway cannot be set up. A supervisor never falls back to older settings after a refusal. |
| **Sandbox** | folders and deliverables labelled above the clearance are hidden (bwrap tmpfs / seatbelt deny / Claude `denyRead`) and denied by the tool guard; the guard also re-reads labels on every call, so a label added or a deliverable created after the start applies at once. |
| **Connectors, secrets, runners** | above clearance: not in the agent's MCP config, refused by the gateway at runtime, unusable by runners; `deny_connectors` removes them all; unlabelled things take `default_label`. |
| **Web tools** | `deny_web`: the office web tools and Claude's `WebFetch`/`WebSearch` are off. |
| **Intake** | rules in `intake:` hold incoming mail (human, trigger, agent) and connector tool results for your review before they reach the recipient (see *Intake review*). |
| **Triggers** | `deny_triggers`: an agent's replies are not posted to Slack/GitHub/GitLab/Linear; other levels above the lowest have their values redacted first. |
| **Mail** | a message from a higher to a lower-cleared agent (not to the human) is blocked, redacted (irreversibly, with the level's rules), pseudonymized (see *Mail placeholders*), or held in the sign-off queue with the redacted text; the sender is told. `log.jsonl` (readable by all) gets no subject of such mail. The inboxes and outboxes of agents cleared above an agent, and the human's (below the top zone), are hidden from it like a labelled folder. |
| **Deliverables** | `research/<topic>` is labelled with the writer's clearance when a write is seen (Claude hooks), or by a label of yours; hidden from lower agents; `memory_search` and `memory_wakeup` drop what an agent is not cleared for. |
| **Prompt** | a generated block in the role prompt: clearance, what is hidden, your zone text, gateway/placeholder rules, egress rules, who is below it, "ask the human when unsure". It names no dictionary term. |

### The AI gateway

For an agent whose level requires it, its supervisor runs a loopback HTTP
proxy (`internal/aigw`) in front of the CLI's model API and points the CLI at
it (`ANTHROPIC_BASE_URL` for Claude Code, also pinned in the agent's own
`settings.json`; `OPENAI_BASE_URL` for codex, opencode, pi). The CLI does not
start unless the gateway does, and if the gateway dies the CLI's requests fail
(fail closed).

- **Out**: every string of the request body (system, messages, tool results,
  documents) is scanned: e-mails, phones, IBAN (mod 97), cards (Luhn), Spanish
  DNI/NIE (letter check), US SSN, IPv4/IPv6, API keys and tokens, private
  keys, the vault's secret values, titled person names, your dictionary
  (customers, projects, people, terms with aliases) and regexes. Per entity the
  level picks: **pseudonymize** (stable `«PERSON_n»`, reversible), **mask**
  (`[REDACTED:email]`), **generalize** (`10.1.2.x`, `<user>@acme.com`, last 4
  digits), **block** (the request is refused with a clear error) or allow.
  Tool schemas, ids, model names and signatures are never touched.
- **In**: placeholders in the model's answer are replaced by the real values,
  in whole JSON bodies and in SSE streams (Anthropic Messages, OpenAI chat and
  Responses), including a placeholder cut across chunks and values inside tool
  call arguments (escaped for the JSON they sit in). The agent and its tools see
  real values; the provider never does.
- **Stable**: a value keeps its token for the life of the mapping (so prompt
  caching still works); the mapping is persisted per agent in the secrets
  folder (0600), never in a file an agent can read.
- **Audit**: counts per entity and per request, never values
  (`sb policy audit`, `sb policy gateway`).
- **New rules at once**: a running gateway loads a changed policy (its
  dictionary, regexes, actions, internal domains) and new vault values before
  its next request, and every few seconds when idle, keeping its mapping:
  a value keeps its placeholder. The agent's level stays the one it started
  with until it restarts. `sb policy import` names the gateways that reload;
  `sb policy gateway` shows the policy version each has loaded (and an error
  if new rules would not load: it keeps the old ones).
- **Example placeholders**: sb's own texts write examples as `«PERSON_n»`,
  a shape no gateway restores. Placeholders a level's `prompt` or
  `description` cites literally (`«PERSON_3»`) are reserved: no value is ever
  given them, so an agent that copies the example never gets a real value
  back in its place. `sb policy import` warns about them, and about an agent
  whose mapping already gave one to a real value.
- **Internal hosts and URLs**: list the company's domains and hosts under
  them become placeholders that say what kind of server they are:

  ```yaml
  dictionary:
    internal_domains: [corp.example, corp.internal]
    host_kinds:                       # before the built-in table; first match wins
      - {match: "forge|scm", entity: gitlab_host}
    host_keep_path: true              # https://«GITLAB_HOST_1»/group/project/-/merge_requests/92
  ```

  The kind comes from the name before the internal domain, matched as whole
  parts (`ci-01`, `pg-main.eu`): the policy's `host_kinds`, then the built-in
  table (gitlab, github, git, atlassian for jira/confluence/wiki, registry,
  ci, monitoring, auth, db, cluster, mail, api), else `host`
  (`«HOST_1»`). Without `host_keep_path` a whole URL is one placeholder
  (`«GITLAB_URL_1»`). An action for `host` in `gateway.actions` applies to
  every kind; one for `gitlab_host` to that kind; `gateway.allow` keeps a
  host. `sb policy explain TEXT` shows the rule that found each span.
- **Refused rather than bypassed**: at a level that requires the gateway, an
  engine other than claude/codex/opencode/pi is refused; a non-Claude engine
  needs an OpenAI-compatible API with `OPENAI_API_KEY` (a login-based session
  talks to an endpoint the gateway cannot take over); a plain-http remote API
  is refused; a non-JSON request (an upload) is not forwarded. A model
  endpoint on loopback (a local model) is exempt: nothing leaves the machine.
  An on-prem endpoint that is not loopback is exempt when a provider entry of
  the agent's level has `gateway_exempt: true` (only with an explicit URL
  pattern, never `any`, `default` or `local`) and the agent's resolved endpoint
  matches it: `sb policy check` and `sb policy gateway` show "exempt: on-prem
  endpoint". An engine whose endpoint is set in its own config (codex, opencode)
  is refused at a gateway level unless exempt: the gateway only takes over
  pi (its `models.json` is pinned), claude (its `settings.json` is pinned) and
  an endpoint set by the office's `OPENAI_BASE_URL`.

**Where an agent's endpoint comes from.** The provider rules and the gateway
need the URL of the agent's model API. `sb policy endpoint` lists what sb
resolves per agent and from where, in this order: your override
(`sb policy endpoint AGENT URL`, kept in the secrets folder, `auto` removes it);
a local model server; the engine's own configuration in *your* files (pi:
the provider of the model in `~/.pi/agent/models.json`, "provider/model" or a
model id a provider lists, else pi's default provider; codex:
`~/.codex/config.toml` `model_providers.<p>.base_url` of the selected
`model_provider`, or `openai_base_url`; opencode: `provider.<p>.options.baseURL`
in `opencode.json`; claude: `env.ANTHROPIC_BASE_URL` in `~/.claude/settings.json`;
`PI_CODING_AGENT_DIR`, `CODEX_HOME`, `CLAUDE_CONFIG_DIR`, `OPENCODE_CONFIG` and
`XDG_CONFIG_HOME` move them); the base URL variable of the office's variables; else the engine's public API. Never a copy in the agent's own
folder, which the agent might write. For a setup sb cannot read, use the
override.

### Intake review (revisión de entrada)

You decide which incoming work is held for your review before it reaches its
recipient (usually god). The rules live in the policy (the `intake:` list, in
the secrets folder like the rest: no agent reads or changes them), so they need
a policy: `sb policy intake add` on an office without one tells you to run
`sb policy init` first. With no rules, nothing is held.

```sh
sb policy intake                                           # the rules, numbered
sb policy intake add from connector when label>=confidential   # anything a connector labelled confidential returns
sb policy intake add from trigger:jira to god when detected    # Jira tasks that hold a sensitive value
sb policy intake add from human to god when detected       # dry-check what you paste, before god sees it
sb policy intake rm 2
sb policy label trigger jira confidential                  # triggers get labels like connectors
```

A rule is `from X [to Y] [when Z]` (words in any order; `from=X` also works;
the file form is `{from: connector, when: "label>=confidential"}`). The first
match is the one recorded.

| Field | Values |
|---|---|
| `from` | `any`, `human`, `trigger[:name]`, `agent[:name]`, `connector[:name]` (system mail from the scheduler, closing time and the harness is never held) |
| `to` | `any`, `god`, `agent:NAME` (for a connector: the agent that made the call) |
| `when` | `always`; `detected` (the AI gateway's detectors, with the recipient level's rules, find an entity in subject and body); `label>=LEVEL` (the source is labelled at or above LEVEL: `labels.connectors`, `labels.triggers`, an agent's clearance) |

A held message is not delivered. It goes to the same queue as mail held for
sign-off (`sb policy signoff`, the Sensitivity zones view), as an item of kind
`intake`: source, recipient and its clearance, what was found (counts and
types; the values only on your screen), the level the text looks like, and
the rule. You can:

- **approve** (`approve ID`): delivered as written;
- **approve redacted** (`approve ID --redacted`, key `d`): the recipient level's
  gateway rules applied, irreversibly (a mail has no way back, so pseudonyms
  become masks);
- **reroute** (`approve ID --reroute AGENT`, key `t`): delivered to another
  agent (add `--redacted` to apply that agent's level);
- **edit** (`approve ID --edit FILE`): your text instead;
- **reject** (`reject ID --reason TEXT`): an agent that sent it is told; a trigger
  or you have no inbox to tell.

You get a toast when something is held; an agent sender is told it was held.
Human-written mail can be held too (`from human`), but nothing is by default.
Approving delivers directly: it is not judged again by `mail_down`.
Triggers go through the same hold: their mail (`from trigger[:name]`) is
filed instead of delivered.

**Connectors** are pulled by agents through tool calls, not mailed, so a
`from connector[:name]` rule holds the *result* of the call. The MCP gateway
files an item of kind `connector` and waits for you (up to
50 s, as the Docker and runner approvals wait); you approve (as is, `--redacted`
or `--edit`) or reject. If you do not answer in time the agent gets "waiting
for the human's review: call again after they approve", and the retry passes
at once: an approval is kept for an identical result (same agent, connector,
tool and text). A rejection is kept too, and returns your reason. Only
the gateway-mediated connectors are covered: the keyless read-only stdio
servers an agent runs in its own sandbox cannot read the policy and are not
held.

### Mail placeholders (`mail_down: pseudonymize`)

Redacting mail that goes down a level loses the thread: the lower agent
answers about `[REDACTED:email]` and nobody knows which one. With
`mail_down: pseudonymize` the values the level's gateway rules pseudonymize
become office-wide placeholders, `«MAIL-EMAIL_1»`, `«MAIL-PERSON_2»`; what
the rules mask, generalize or block stays so. The map (real values) is
`policy/mailmap.json` in the office's secrets folder, like the gateway's.

- **Down**: the lower agent gets only placeholders, in the subject and the
  body (so in its inbox and whatever it writes from them). The same value
  always gets the same placeholder, in every conversation. Each placeholder
  is labelled with the highest zone it came down from.
- **Up**: when mail reaches an agent cleared for a placeholder's zone (the
  answer, a forward, mail from anyone), the office puts the real value back;
  for anyone else it stays a placeholder. The human's copy always gets the
  values. A message released from the sign-off queue is treated the same.
- **Gateway**: the `MAIL-` namespace is not the gateway's (`«EMAIL_1»`): the
  lower agent's gateway detects nothing in a mail placeholder and never
  restores one, so its model sees exactly what the agent got.
- **Audit**: `mail-down` records the counts per kind (`pseudonymized`), and
  `mail-restore` how many were put back for whom; never values.
- Agents cleared below a zone that pseudonymizes are told in their prompt to
  use the placeholders as they are.

### Dry run: `sb policy explain`

```sh
sb policy explain 'Pay Acme Corp, IBAN ES91 2100 0418 4502 0005 1332, ana@corp.es'
echo "$TEXT" | sb policy explain --level confidential -
sb policy explain --to ann "…"          # the level of agent ann, and the intake rules for it
```

Shows every entity found (type, value, position), and for each level (or the
chosen one): the text as the model would see it under the gateway's rules,
whether it would be blocked, which agents may receive it by mail as written
and what `mail_down` would do for the lower-cleared ones (block, redact,
pseudonymize or sign-off), and which intake rules would hold it (a `label>=` rule depends on
the source, not the text). Values are printed to your terminal only, never
logged. Like the rest of `sb policy`, it refuses to run with `SB_AGENT` set.

### Limits and residual risks

- The gateway protects the **model channel**. A shell tool can still reach the
  network (the sandboxes share the network) and a connector or web tool can
  carry data out: use `deny_web`, `deny_connectors` and your network policy.
- Detection is pattern, checksum and dictionary based: free-text names and
  facts that are not in your dictionary and match no detector go out. Treat the
  dictionary as part of the policy.
- Codex/opencode/pi support is the base-URL contract of an OpenAI-compatible
  API with a key; it is tested against fake APIs only, not against the real
  CLIs. Gemini and the other engines are unsupported at gateway levels.
- Deliverable labels are recorded from Claude's write hook; engines without it
  fall back to `labels.deliverables` and `default_label`. `tasks.json` and
  `board.md` are shared by every agent and are **not** filtered: the prompt asks
  zone agents to keep sensitive detail out of them.
- Above the lowest level an OS sandbox is mandatory, because the clearance and
  the policy are only out of an agent's reach while its shell is contained.
- Retention is applied by `sb policy prune` to the policy audit log and filed
  mail of the agents; transcripts kept by a provider or a CLI are out of reach.

## Skills

Agent skills (folders with a `SKILL.md`), as in Scranton Branch. The
bundled office skills (temporal date ranges, hive sync, audit...) ship
inside `sb` and reach every agent (the date ones ask `sb when last7Days`); office skills are installed once into
`hive/skills/store/` and given to every agent or to some.

```sh
sb skills list
sb skills add ./my-skill                     # a folder (links skipped, never followed)
sb skills add skill.zip --agents jim,pam     # .zip .tar .tar.gz .tgz (zip-slip safe, 50 MB / 5000 files)
sb skills add https://github.com/anthropics/skills/tree/main/skills/pdf
sb skills add git@github.com:me/skills.git --path skills/foo
sb skills enable foo jim · sb skills disable foo · sb skills remove foo
sb skills market list | browse [catalog|anthropics|<yours>] [words] [--refresh] | install <name> | add <github url>
```

On every start sb syncs `hive/.skills/<agent>/` (outside every agent's
writable set) and hands it over per engine: Claude Code loads it as the
`office` plugin (`--plugin-dir`, skills as `office:<name>`), Codex gets a
copy in its own `CODEX_HOME/skills`, other CLIs get a short skills index in
their role prompt. The sync is idempotent and no-follow, and a skill file you
edit there is never overwritten or removed (sha256 manifest). The network is
used only by `add <url>` and `market browse/install`.

## Semantic memory (MemPalace)

Like Scranton Branch, the office's memory can search by meaning through
the [MemPalace](https://pypi.org/project/mempalace/) CLI. Without it
everything still works with keyword search (SQLite FTS5), and the TUI,
`sb memory status` and every `memory_search` answer say
`keyword search (install mempalace for semantic)`.

Install it for your user (nothing system-wide), then fetch its embedding
model once (the only time it goes online; every search and mine runs with
`HF_HUB_OFFLINE=1`):

```sh
pipx install mempalace          # or: uv tool install mempalace
sb memory download-model        # MiniLM by default; SB_MEMPALACE_MODEL=embeddinggemma for the larger one
sb memory status                # mode: semantic (mempalace)
```

sb finds the CLI on `PATH`, in `~/.local/bin` (where pipx and uv put it),
in uv's and pipx's tool folders, or in `/opt/homebrew/bin` and
`/usr/local/bin`. `SB_MEMPALACE=/path/to/mempalace` picks one, and
`SB_MEMPALACE=off` turns semantic search off.

- **One palace per office** in `hive/palace`, with a wing per agent plus
  `research` and `lists` (an agent with one of those names gets a wing
  apart). sb is its only writer.
- **Mining** runs outside every sandbox. Every router pass checks whether a
  pass is due (every 10 minutes, backing off to 30 while MemPalace keeps
  quarantining segments) and starts `sb memory mine` in the background.
  `sb memory mine` runs one pass now. Each wing is first copied into
  `hive/palace-stage/<wing>/` with the hive's no-follow file helpers: no
  link is followed, hard links and special files are skipped, and only
  text notes (`.md`, `.txt`, ...) pass the ignore rules (`settings.json`,
  `cursor.json`, `inbox/`, `outbox/`, `.codex/` and every dot folder,
  `mcp.json`, `guard.json`, `role.json`, `identity.md`, `hires/`,
  `memory-outbox/`). MemPalace only reads that copy. A wing whose notes did
  not change is not mined again.
- **What gets mined**: each agent's folder (its `memory.md` and notes),
  what it saved with `memory_remember`, `research/` and `lists/`.
- **Search** (`memory_search`, `sb memory search`, the Memory view) asks
  the palace first, then fills up with keyword hits from `memory.db`, so a
  memory saved a minute ago is found before it is mined. If MemPalace fails,
  the answer falls back to keywords and says why.
- **Start of a task** (`memory_wakeup`, `sb memory wake-up [agent]`): MemPalace's
  own digest (`mempalace wake-up`) of the whole office or of one agent.
  Without MemPalace it lists the newest remembered items.
- **Sandboxed agents** cannot write the hive. Under bubblewrap or
  sandbox-exec, `memory_remember` queues the note in the agent's own
  `memory-outbox/`, and the router files it into `memory.db` with the
  folder's owner as author. Claude Code agents write it directly.
  MemPalace cannot open a read-only palace either, so a sandboxed search
  runs on a private copy in the agent's own temp folder, refreshed once per
  mine pass (up to 512 MB; links are not copied).
- **Cleanup**: MemPalace renames a suspect segment aside
  (`<uuid>.drift-<stamp>`) and never deletes it. Every pass removes the old
  copies and keeps the newest two and anything under 10 minutes old.

**Condensing long notes** (on by default). An agent's `memory.md` grows for
ever. The router looks every 30 minutes for
one past 64 KB (or past 50 sections, from 16 KB up) and rewrites it: the
pinned facts stay, the newest 12 sections stay word for word, and the older
ones become one summary. A headless `claude -p` on Haiku writes it, so **it
spends your tokens** (`sb memory condense --off` stops that) and needs the `claude` CLI. The call has no tools, hooks
or MCP servers. `sb cost` does not count it: `log.jsonl` has the cost of each
one (`condense`, `condense-abort`).

The old file is kept in `hive/backups/<time>/<agent>/memory.md`. The rewrite
is refused, and the file left alone, if it lost a pinned fact or a recent
section, is not smaller, or the agent wrote to the file meanwhile. After a
failure that agent waits a day. A paused office or agent is left alone.

```sh
sb memory condense            # on or off, and the settings
sb memory condense --off      # for this office (--on: back on)
sb memory condense --set model=sonnet --set over-kb=128   # also sections, keep, every (minutes)
sb memory condense --reset    # the default settings
sb memory condense jim        # jim's now, also when it is off
```

In the TUI: `z` in the Memory view.

## Cost, the breaker and usage limits

**Cost.** `sb hook claude` reads the agent's session
transcript (`transcript_path` from the hook payload) incrementally on
Stop, SubagentStop and at most every 10 s on PostToolUse. It prices each
assistant message by its own model, counts a message written as several
lines once, and stores the totals per agent, day (local) and model in
`hive/cost.db` (pure Go SQLite). The read cursor moves in the same
transaction, so a line is never counted twice. The transcript is read
only below `~/.claude/projects` (or `$CLAUDE_CONFIG_DIR/projects`), never
through a link. Prices live in `internal/cost/pricing.json` (ported from
Scranton Branch's `pricing.ts`): ordered regexp rules, first match wins.
To change a price without rebuilding, put rules of the same shape in
`hive/pricing.json`. They are tried first.

```sh
sb cost                  # this office, per agent, all time
sb cost --today          # today only
sb cost --office         # one line per office of this herdr session
sb cost --json
```

**Codex and Gemini** agents are counted from their own session files:

- Codex: the rollouts in `agents/<name>/.codex/sessions` (the
  `token_usage_record` lines, or `token_count` in versions before 0.160).
- Gemini CLI 0.40 or later: `~/.gemini/tmp/<project>/chats/*.jsonl`
  (`tokens` of each message). Older versions wrote another format, which is
  not read.

These CLIs run whole inside the OS sandbox, hooks included, and the ledger
is read-only there. So the router reads the session from outside, at each
agent state change, and halts the agent when a cap is reached. The budget
note at 80 % does not reach them.

Their prices are the published API list prices, also for an agent that runs
on a subscription. A model without a published price (or with a name that
`pricing.json` does not know) keeps its tokens, costs $0 and is named under
the table of `sb cost`; `token_cap` still holds it. Every other CLI has no
cost here: its session format is not confirmed.

**Breaker** (`breaker.ts`). It runs in each agent's own hook, so it needs
no daemon. The first step is a steer: a note added to the running turn.
The second step is a halt:

- the turn stops (`continue: false`);
- every tool call is refused;
- prompts are blocked;
- nudges and the human's queued chat wait;
- you get a toast.

`sb limits reset <agent>` (or `--all`) lifts the halt. It also gives the
agent a fresh allowance for the rest of the day: the caps count again from
the reset. Caps are off unless you set them in `office.json`, with `sb
limits set <key> <value>` or by hand (while a hand edit is not valid JSON,
the last good settings stay in force and `sb limits` says so):

| Key | Default | Meaning |
|---|---|---|
| `cost_cap_usd` | 0 (off) | What one agent may spend per day, in USD |
| `office_cap_usd` | 0 (off) | What the whole office may spend per day; past it every agent halts |
| `token_cap` | 0 (off) | Work tokens (input + output + cache writes, not cache reads) per agent per day |
| `cap_warn_pct` | 80 | A cap steers at this percent, halts at 100 |
| `runaway_repeat` | 8 | The same tool call with the same input N times in a row steers; 2N halts. Negative: off |
| `runaway_tool_calls` | 0 (off) | N tool calls without progress (no file written, no hive message, no human prompt) steers; 2N halts |
| `limit_wait_secs` | 900 / 120 | How long a limit without a reset time pauses nudges (usage limit / 429 or overload) |
| `error_storm` | 5 | N API errors (not usage limits: transcript error records and `StopFailure` hooks) within `error_window_secs` (300) trip the signal breaker. Negative: off |
| `token_velocity_per_min` | 0 (off) | More work tokens a minute than this (over the last 5 minutes) trips it |
| `no_progress_mins` | 0 (off) | This long without a file written, a hive message or a human prompt while spending trips it; a newer file in the agent's folder or worktree (a shell wrote it) counts as progress |
| `breaker_ladder` | `steer` | How far a signal trip climbs, one step per `ladder_step_secs` (120) while it holds: `steer` (warn, then a note in the turn), `halt` (then a halt, as a cap) or `stop` (then the router closes its pane) |

Every step of a signal trip is logged (`breaker-trip`), toasted, kept per
agent and shown at the bottom of Cost / Limits and in `sb limits`; a signal
that clears resets the ladder, and `sb limits reset` clears it too.

`sb limits` lists the caps and each agent's spend today and state.

**Provider usage limits.** Before the router types any automatic text (an
inbox nudge or a stall ping) into an idle agent, it checks two places:

- the agent's transcript, for new API error records;
- the last lines of its pane, with herdr `pane.read`.

It looks for a Claude Code limit stop: "You've hit your session limit ·
resets 3pm", "5-hour limit reached", "Usage limit reached · continuing
automatically at…", "/rate-limit-options to re-arm". It also looks for a
429, an overload, or the limit texts of Codex and Gemini. When it finds
one, the agent is limited until the reset time. While it is limited:

- `$sb_limit` shows `limited→15:00`;
- a toast gives the reset time;
- nudges and stall pings to it pause, and its mail stays unread;
- your own chat is still typed in, as in the original app.

A short-lived `sb limits wake` (one per office, under a flock) sleeps
until the reset. It then checks the pane again. If the notice is gone,
the limit is lifted, a toast says nudges resume, and a router pass
delivers what waited. If the notice is still there, it waits again. An
agent seen working again, or a prompt it accepts, is no longer limited.

**Switching accounts.** A limit belongs to the account that hit it. sb
notes which account each provider is logged in as, without reading any
secret: Claude's `oauthAccount.accountUuid` in `.claude.json` (only a hash
is kept; `.credentials.json` is never opened), and the file identity
(inode, size, time) of Codex's `auth.json` and Gemini's
`google_accounts.json`, never their contents. After `/login` with another
Claude account, the old account's limits are lifted (a toast, `limit-cleared`
in the log), the old notice still on screen no longer counts, the usage
windows show "—" until the new account reports, and a router pass delivers
the mail that waited. A Codex `auth.json` also changes on a token refresh,
so there the panes are only checked again: an agent whose notice is still
on screen is held again. When sb cannot tell (an API key, a Codex account
switch with the notice still showing), say it yourself:
`sb limits clear [agent|--provider claude|codex|gemini|--all]`, the
`Office: clear usage limits` action, or `l` (this agent) / `L` (all, and
the windows) in Cost / Limits. The breaker is untouched.

**Usage windows (5-hour and weekly).** On a Claude Pro/Max or ChatGPT plan
the dollar cost says little: the plan's windows are the limit. The top of
Cost / Limits shows, per provider, how much of the 5-hour window and of the
week is used, with a bar, the percentage and "resets in 2h 05m". Claude's
per-model weekly caps (Opus, Sonnet) show when the plan has them. Each
provider says when it was last seen. A bar turns amber at 80% and red at
95%. The header shows `5h 42% · wk 61%` when there is room. A herdr toast
says so the first time a window passes 80% and again at 95% (once per level
per window; a window that resets starts over). The router looks at most
once a minute. Change the levels in Setup → office settings, *Usage alerts
at* (`70,90`, or `off`), saved as `usage_alerts` in `office.json`. No
credentials are read:

- Claude: each Claude agent's own `settings.json` sets its status line to
  `sb statusline`. Claude Code passes it the plan's `rate_limits`; sb saves
  the latest office-wide in `hive/.cost/ratelimits.json` and prints
  `model · 5h 42% · week 61%` as the agent's status line. Your own
  `statusLine` in `~/.claude/settings.json` is untouched: only the agents'
  settings get sb's.
- Codex: the newest `token_count` event in the agents' rollouts
  (`agents/<name>/.codex/sessions`) carries its primary and secondary
  windows.
- Gemini CLI and the other engines expose no plan window without an API
  call, so they are not shown.

An API-key account has no windows: the block then says none was seen yet.

## How it works

| Piece | What it does |
|---|---|
| `sb hire` / `sb orchestrator` | Writes the agent's folder and config, opens a pane with `layout.apply`, starts the CLI with `agent.start`. A name that is already live is adopted, never started twice. A slow start is adopted, not retried. |
| OS sandbox | Claude Code uses its own sandbox, configured in `settings.json` (`failIfUnavailable`, no unsandboxed commands, `denyWrite` on control files, keys hidden). Other CLIs run inside bubblewrap on Linux or sandbox-exec on macOS; their supervisor (`sb run`) stays outside. Without a sandbox, sb fails closed. herdr's own socket and folder are hidden from every agent: whoever can talk to herdr can type into any pane. A wrapped CLI gets a socket that only lists agents, shows toasts and reports on its own pane. |
| `sb hook claude`, `codex`, `gemini` | PreToolUse runs the tool guard: path containment, control files, other agents' folders, and git. It fails closed when the policy is unreadable, and refuses the shell when there is no OS sandbox. PostToolUse, UserPromptSubmit and SessionStart steer new mail into the running turn. Stop never blocks. It also feeds the activity and the cost ledger. |
| Hive mail | Uses Scranton Branch's on-disk layout and message format. Ids come from a monotonic sequence, and outboxes are routed oldest first. |
| Router | Runs `sb route` from herdr's `[[events]]` hook on every agent state change, so there is no daemon. It moves outboxes to inboxes, wakes idle agents with `agent.prompt`, and puts the inbox count in the sidebar. A burst of events runs one pass at a time: a pass that finds another running leaves a mark and exits, and the running one makes one more pass for all of them (`hive/.route.lock`). `sb watch` does the same job without the plugin. |
| `sb mcp` | Gives each agent the tools `hive_reply`, `hive_send`, `hive_inbox`, `hive_done`, `hive_roster`, `memory_wakeup`, `memory_search`, `memory_remember` and `task_cancel`. God also gets `hire_request`, `temp_request`, `archive_request` and `schedule`; an agent with a temp quota gets the two for temps. |
| Shared memory | `memory.db`, SQLite with an FTS5 index in the hive (pure Go), always there; and, when MemPalace is installed, a semantic palace per office (`hive/palace`). See [Semantic memory](#semantic-memory-mempalace). |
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

## Development

```sh
go test ./...                     # unit tests (guard tests ported from Scranton Branch); CI runs them on Linux (macOS: frozen, by hand)
scripts/release.sh v0.0.0-dev linux amd64 dist   # one release archive (see Releases)
scripts/sbtest.sh up              # isolated herdr server: HOME=/tmp/sbhome, session sbtest
scripts/e2e.sh                    # end to end against it, with a fake claude herdr recognises
scripts/e2e-bwrap.sh              # a fake Codex inside the real bubblewrap: tools, connectors, escapes, own server
scripts/e2e-cost.sh               # cost, breaker and usage limits, own server (HOME=/tmp/sbhome-cost)
scripts/e2e-automation.sh         # temps, schedules, pause, task changes: a session and a HOME of its own
scripts/sbtest.sh down
```

The test server uses its own HOME, so linking the plugin there never
touches your own herdr.

## Releases

Releases are built by `.github/workflows/release.yml` from a version tag.

```mermaid
flowchart LR
    tag["git push origin v0.2.0"] --> test["test (ubuntu):<br/>gofmt, go vet, go test,<br/>go vet for darwin"]
    test --> build["build: scripts/release.sh<br/>linux amd64/arm64,<br/>darwin amd64/arm64"]
    build --> smoke["smoke test: unpack,<br/>sb version, build.sh --install"]
    smoke --> sums["SHA256SUMS"]
    sums --> pub["GitHub release<br/>(notes from the commits;<br/>a tag with '-' is a prerelease)"]
```

To cut one, from an up-to-date `main` whose CI is green:

```sh
git tag -a v0.2.0 -m "v0.2.0"
git push origin v0.2.0
```

- Tags are `vMAJOR.MINOR.PATCH`, optionally `-rc.1` and the like (a
  prerelease). The tag is the version: `sb version` prints it and the
  archive's `herdr-plugin.toml` carries it; the files in the repository are
  not edited.
- Each archive, `scranton-branch-herdr_<version>_<os>_<arch>.tar.gz`, is a
  plugin folder: `bin/sb` (static, CGO off, `-trimpath`), `herdr-plugin.toml`,
  `scripts/build.sh` (which installs the prebuilt binary), `scripts/install.sh`,
  README, LICENSE, NOTICE and `docs/`. The same commit gives the same bytes.
  WSL uses the linux archives.
- `SHA256SUMS` covers the archives and `install.sh`.
- Actions → Release → *Run workflow* with a version is a dry run: it tests
  and builds, and keeps the archives as a workflow artifact for 14 days;
  nothing is published.
- macOS is frozen and never blocks a release: the darwin binaries are
  cross-compiled on Linux, best effort (a darwin build or vet that fails is
  a warning, and that archive is left out), and no macOS runner is used. The
  frozen macOS tests run only by hand in `ci.yml`.
- Pushing the same tag again (after deleting the release's assets or not)
  uploads the assets over the old ones.

Locally, `scripts/release.sh v0.2.0 darwin arm64 dist` builds one archive the
same way, and `SB_RELEASE_URL=file://$PWD/dist sh scripts/install.sh --version
v0.2.0` installs from it (after `cd dist && sha256sum *.tar.gz > SHA256SUMS`).
A source build stamps the version from `git describe` (`0.2.0-3-gabc1234`), or
`0.1.0-dev` without tags.

## License

Apache License 2.0: [LICENSE](LICENSE). Credits:
[NOTICE](NOTICE).
