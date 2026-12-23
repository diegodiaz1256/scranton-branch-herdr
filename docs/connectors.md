[← Documentation](README.md)

# Connectors, secrets and runners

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
sb connectors add bb --preset bitbucket --agent jim --set BITBUCKET_URL=https://bitbucket.example.com   # self-hosted (Data Center, Server)
sb connectors add bba --preset bitbucket-api --agent jim --set base_url=https://bitbucket.example.com/rest/api/1.0
sb connectors add db --preset postgres --set DATABASE_URI=env:STAGING_DB_URL
sb connectors add api --rest https://api.example.com/v1 --token op://Dev/api/key --method POST --host uploads.example.com
sb connectors add my --secret API_KEY=... --env REGION=eu -- npx -y some-mcp-server
sb connectors grant gh pam · revoke gh jim · edit gh --set KEY=VALUE
sb connectors grant gh pam --read-only         # pam may look, not change (--read-write undoes it)
sb connectors versions · update gh             # the package version each one runs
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
- **Tools an agent does not see.** Every agent has `connector_tools`: per
  connector of the office, what a read-only grant hides (by name), which
  connectors exist and are not given to it, and toolsets the server itself
  keeps closed (GitLab lists its core tools only; its `discover_tools` opens
  the others for a session, `GITLAB_TOOLSETS` for good), each with the command
  you would run. A server behind a read-only grant also says so when it
  starts. The names come from the last list the server gave (a session, or
  `sb connectors test`).
- **Pinned versions.** A connector that runs an npm or PyPI package (`npx`,
  `uvx`) is pinned to the newest version of the day it is added; without that,
  each start would run whatever was published last, with your key. `sb
  connectors versions` shows what each one runs and what is newer. `sb
  connectors update <id> [VERSION]` (`u` in the dashboard) says from what to
  what and whether it is a big step, asks, tests the new one and goes back if
  it fails. `sb connectors unpin <id>` follows the newest again. Connectors
  added before this are not pinned: `sb doctor` lists them and `sb doctor
  --fix` pins them. The version is looked up with your `npm` (its registry) or
  on pypi.org; nothing is installed for that.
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
  server whose preset knows its API (GitHub, GitLab, Bitbucket, Slack, Notion, Sentry)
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
