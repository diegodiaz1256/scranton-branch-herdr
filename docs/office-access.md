[← Documentation](README.md)

# Office access: Git over SSH, Docker, web tools, default models

## Git over SSH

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

## Raw SSH (any command, any of your keys)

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

## Docker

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

## Office web tools, default and local models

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
