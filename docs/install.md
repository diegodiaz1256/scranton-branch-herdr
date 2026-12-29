[← Documentation](README.md)

# Install

## Install

Step by step for a new computer, with updating, moving your offices and
troubleshooting: [docs/INSTALL.es.md](INSTALL.es.md) (Spanish).

You need herdr 0.9.5 or later on Linux, WSL or macOS, and Go 1.26 or later
to build from source.

### From a release (no Go needed)

Each release on GitHub has a ready plugin folder for Linux and WSL (amd64,
arm64) and macOS (Intel, Apple silicon; beta, see [macOS](#macos)), with a `SHA256SUMS` file.
`scripts/install.sh` picks the archive for your machine, checks its
checksum, unpacks it to `~/.local/share/scranton-branch-herdr` and installs
`~/.local/bin/sb`:

```sh
curl -fsSL https://raw.githubusercontent.com/diegodiaz1256/scranton-branch-herdr/main/scripts/install.sh | sh
herdr plugin link ~/.local/share/scranton-branch-herdr    # once
sb doctor
```

`sb doctor` checks the machine (sandbox, herdr, plugin link, keys, engines and
logins, this build) and each office: its memory index, agents on an old sb,
approvals that wait too long or belong to an agent that no longer runs, agents
outside the office's workspace, and failing connectors. Each problem comes with
its fix; `sb doctor --fix` does the ones that need no decision of yours.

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

macOS is beta: it builds, its tests run on a Mac in CI, but nobody has run a
full office on one for long. Start with `sb doctor`.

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
  Agents in it cannot connect to herdr's sockets, nor run `open`,
  `osascript`, `launchctl` (they start programs outside the sandbox) or
  `security` (it prints Keychain passwords; allowed when the `gh` or `git`
  login is exposed to the agent). So a CLI's browser login does not open from
  inside: sign in once in a normal terminal first.
- **Alt shortcuts**: a Mac terminal types symbols with Option unless told
  otherwise. Make only the *left* Option act as Alt, so the right one still
  types `@`, `#`, `|`, `[`, `]` (needed on Spanish and other layouts).
  Ghostty: `macos-option-as-alt = left`. iTerm2: Profiles > Keys > Left
  Option key: Esc+. Terminal.app has one switch for both keys, so prefer
  another terminal on such a layout, or use the prefix keys.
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

CI (`.github/workflows/ci.yml`) runs the whole `go test` suite on
ubuntu-latest and macos-latest (Apple silicon), the seatbelt profile under
the real `sandbox-exec` included, and cross-builds for darwin on Linux. The
macOS job does not fail the workflow yet. **Not tested live on macOS**: a real
herdr server and plugin link, agents running inside seatbelt end to end,
Docker Desktop/Colima proxying, the SSH relay's peer check, voice/phone
bridging, the `scripts/e2e*.sh` suites (they use bubblewrap and `setsid`),
and where herdr and herdr-core keep their sockets and state on a Mac (sb
assumes `~/.config/herdr`). If something misbehaves, `sb doctor` first, then
open an issue.
