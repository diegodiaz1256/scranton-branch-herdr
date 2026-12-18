# scranton-branch-herdr

A [herdr](https://herdr.dev) plugin that brings Scranton Branch's team layer
to herdr's TUI: an orchestrator (god), hive mail between agents, a tool
guard, an OS sandbox for every agent, shared memory, connectors, skills and
a cost breaker.

It is one static Go binary, `sb` (about 16 MB, CGO off), with no Node,
Electron, Python or resident daemon. herdr does the terminals, panes, agent
states, safe prompt delivery, notifications and restore. `sb` adds only what
herdr lacks.

**Documentation: [docs/](docs/README.md)**

## What you get

- **Offices**: a team of agents (Claude Code, Codex, Gemini, OpenCode, pi…)
  around an orchestrator, each in its own pane, folder or git worktree,
  over one or several project folders.
- **Hive mail** between agents and you, routed on herdr's events: no daemon.
- **A sandbox for every agent**: bubblewrap on Linux and WSL, seatbelt on
  macOS, Claude Code's own sandbox, plus a tool guard on every call. Keys,
  cloud logins and sb's secrets are never visible to an agent.
- **Office channels** that keep keys outside: connectors (MCP and REST),
  secrets and runners, git over SSH, a filtered Docker socket, web tools.
- **Approvals** in one queue: permission questions, hires, Docker images,
  SSH sign-ins.
- **Sensitivity zones**: a company AI policy turned into enforcement, with
  an AI gateway that pseudonymizes what leaves.
- **Shared memory**, skills, schedules, triggers, and a cost breaker.
- **Management from herdr's UI**: actions, a dashboard, sidebar tokens and
  shortcuts.

## Install

Linux, WSL or macOS (macOS is [frozen](docs/install.md#macos)), herdr 0.9.5
or later. From a release, without Go:

```sh
curl -fsSL https://raw.githubusercontent.com/diegodiaz1256/scranton-branch-herdr/main/scripts/install.sh | sh
herdr plugin link ~/.local/share/scranton-branch-herdr
sudo apt install -y bubblewrap socat      # Linux and WSL: the agents' sandbox
sb doctor
```

From source (Go 1.26 or later):

```sh
git clone https://github.com/diegodiaz1256/scranton-branch-herdr.git && cd scranton-branch-herdr
./scripts/build.sh --install && herdr plugin link "$PWD"
```

More, including macOS, updates and troubleshooting:
[docs/install.md](docs/install.md) (in Spanish:
[docs/INSTALL.es.md](docs/INSTALL.es.md)).

## Quick start

From a pane inside herdr:

```sh
sb office new acme --project ~/project   # an office (its own hive), god starts
sb hire jim --role "backend dev"         # works in the office's project
sb send god "Plan the auth refactor and split it between jim and pam"
sb status                                # roster, herdr state, inbox
```

Or do it all from herdr's UI: **Office: manage** in the command palette.
See [Using sb](docs/usage.md) and [herdr's UI](docs/herdr-ui.md).

## Security at a glance

```mermaid
flowchart LR
    tc["agent's tool call"] --> perm["permission mode"] --> guard["tool guard"] --> os["OS sandbox"] --> chan["office channels<br/>(keys stay outside)"] --> pol["office policy"] --> out(["outside"])
```

Every agent writes only in its own folders, never sees your keys, cloud
logins or sb's secrets, and reaches anything powerful only through a
channel that checks its rules and logs the call. Every widening is a
switch for one agent, turned on by you (or by god, for the powers you gave
it). If a layer cannot be set up, the agent does not start. The full model,
with what is hidden, every switch and who may turn it on:
[docs/security.md](docs/security.md).

## Documentation

| Page | What is in it |
|---|---|
| [Install](docs/install.md) | releases, from source, macOS, `sb doctor` |
| [Architecture](docs/architecture.md) | the pieces and how they fit; how it works |
| [Security model](docs/security.md) | sandbox, what agents see, switches, approvals, channels, policies |
| [Using sb](docs/usage.md) | offices, engines, hires, temps, schedules, triggers, pause |
| [herdr's UI](docs/herdr-ui.md) | dashboard, actions, sidebar, shortcuts |
| [Connectors, secrets and runners](docs/connectors.md) | MCP and REST connectors, the vault, runners |
| [Office access](docs/office-access.md) | git over SSH, raw SSH, Docker, web tools, models |
| [Sensitivity zones](docs/policy.md) | the policy file, enforcement, the AI gateway, intake |
| [Skills and memory](docs/skills-and-memory.md) | skills, shared and semantic memory |
| [Cost](docs/cost.md) | the cost ledger, the breaker, usage limits |

## Contributing

Pull requests are welcome. Say why, explain what changes, and keep it to the
quality bar: [CONTRIBUTING.md](CONTRIBUTING.md).

## License

Apache License 2.0: [LICENSE](LICENSE). Credits:
[NOTICE](NOTICE).
