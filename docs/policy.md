[← Documentation](README.md)

# Sensitivity zones (company AI policy)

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

## The policy file (YAML or JSON)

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

## What is enforced, where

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

## The AI gateway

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

## Intake review (revisión de entrada)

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

## Mail placeholders (`mail_down: pseudonymize`)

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

## Dry run: `sb policy explain`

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

## Limits and residual risks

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
