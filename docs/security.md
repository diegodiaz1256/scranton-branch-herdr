[← Documentation](README.md)

# Security model: sandbox, permissions and policies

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

## What every agent gets, and what it never sees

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

## Switches: what can be turned on, by whom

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
| Docker through the office | off | you; god (*Docker*): `read` or `manage` | `sb access docker read\|manage\|off jim` | its own filtered Docker socket ([Docker](office-access.md#docker)) | the real socket, privileged containers, host namespaces, mounts outside its folders |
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

## Approvals: who answers a permission question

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

## Office channels: keys stay outside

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

- **Connectors** ([Connectors](connectors.md#connectors)): the gateway checks the grant on
  every message, starts the server with its keys in its own environment
  only, masks every key in every answer (also base64-, URL- and
  JSON-encoded). `--read-only` grants keep an agent to read tools.
- **Secrets and runners** ([Secrets and runners](connectors.md#secrets-and-runners)): an
  agent asks for a runner by name; it cannot change its command, add
  arguments or read the environment. The runner runs in a sandbox like the
  agent's, output masked and capped.
- **Git over SSH** ([Git over SSH](office-access.md#git-over-ssh)): only git's own services,
  for a checked repository path, against per-agent `host:repo` rules with
  `read` or `write` and allowed refs, port taken from the remote. `always`
  learns the refs the agent actually pushed (`sb/<agent>/*`), never main or
  master.
- **Docker** ([Docker](office-access.md#docker)): a filtering
  proxy of the Docker API; objects labelled per office and agent, dangerous
  options refused at create, binds only of the agent's own folders,
  resource defaults, an image allow-list, approvals for new images and
  builds.
- **Raw SSH** ([Raw SSH](office-access.md#raw-ssh-any-command-any-of-your-keys)): an
  ssh-agent relay that signs only sign-ins to allowed hosts you approved.
- **Web tools**: fetch and search from the gateway; no private, loopback,
  link-local or cloud metadata address, also not after a redirect.

## Policies (sensitivity zones), in short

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
risks: [Sensitivity zones](policy.md#sensitivity-zones-company-ai-policy).

## What this does not protect against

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
  risks](policy.md#limits-and-residual-risks).
- Sandbox Off means none of this applies to that agent's shell.
