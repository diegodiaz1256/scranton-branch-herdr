---
name: capabilities
description: |
  Your capability catalog. Lists the office tools you have (hive mail, shared
  memory, connectors), the temporal date-range skills and where deliverables
  go, and exactly how to use each. Read-only. Consult it whenever you are
  unsure what tools or integrations you have or how to call them.
allowed-tools:
  - Bash
---

# Capability Catalog

You are one agent of an office of coding agents, each in its own herdr pane.
This catalog says **what you can use and how to call it**, so you do not have
to guess.

## 1. Your environment

The office sets these variables (use them; do not hard-code paths):

- `SB_AGENT`: your name in the hive.
- `AGENT_DIR`: your own hive folder (`identity.md`, `memory.md`, `inbox/`,
  `outbox/`).
- `SB_HIVE`: the shared hive (`PROTOCOL.md`, `board.md`, `tasks.json`,
  `research/`).
- `SB_SKILLS_DIR`: your office skills, one folder each.
- `SB_BIN`: the office's own `sb` program.

`$SB_HIVE/PROTOCOL.md` is the index of the coordination protocol; open only
the topic you need.

## 2. Office tools (the `sb` MCP server)

- **Hive mail.** `hive_inbox` lists your unread messages, `hive_reply`
  answers one (and files it), `hive_send` starts a new one, `hive_done` files
  messages that need no answer, `hive_start` marks a request you will finish
  in a later turn as in progress (and what it waits for), `hive_roster` shows who is on the floor.
  Finish every request with `hive_reply` (`act: done`, or `refuse` and why).
- **Shared memory.** `memory_wakeup` gives a short digest for the start of a
  task. `memory_search` recalls what the office already knows: search it
  before you read files or redo work. `memory_remember` saves a
  fact, decision or lesson for everyone.
- **Hiring** (orchestrator only). `hire_request` asks for a new agent.

If your CLI shows no `sb` tools, use the files: read `$AGENT_DIR/inbox/`, and
write one message JSON into `$AGENT_DIR/outbox/` (the format is in
`$SB_HIVE/protocol/messages.md`).

## 3. Connectors

External services (GitHub, a database, a REST API...) reach you as MCP tools
of your session, when the human connected them and gave them to you:

- MCP connectors appear as their own server, with that service's tools.
- REST APIs appear under the `sb-integrations` server: `integration_list`
  says which ones you have, `integration_request` calls one.

The office adds the credentials. You never see a key, and you never ask for
one. Some connectors are read-only for you: a refused write says so. If a
service you need is not there, tell `god` and go on with the rest.

## 4. Deliverables

Documents for the human go in `$SB_HIVE/research/<yyyy-mm-dd>-<topic>/`: one
main document per folder. Say the path when you report.

## 5. Temporal skills: concrete date ranges, relative to now

When your task is time-scoped, resolve the dates instead of computing them by
hand. Each skill prints inclusive civil dates (`YYYY-MM-DD`, your local
timezone) **and** the half-open `[startUtc, endExclusiveUtc)` instants for
timestamp queries. All are read-only.

| Skill | Range it resolves |
| --- | --- |
| `/today`, `/yesterday` | the single civil day |
| `/thisWeek`, `/lastWeek` | ISO week (Mon-start); this = Mon→today, last = prior full week |
| `/last7Days`, `/last30Days` | rolling N-day window ending today |
| `/thisMonth`, `/lastMonth` | this = 1st→today; last = prior full month |
| `/thisQuarter`, `/lastQuarter` | this = quarter-start→today; last = prior full quarter |
| `/thisYear`, `/lastYear` | this = Jan 1→today (YTD); last = prior full year |

For any other window use `/temporal`, or call the resolver directly:

```bash
"$SB_BIN" when last30Days   # one window
"$SB_BIN" when --json 90d   # JSON only
"$SB_BIN" when --list       # keywords
```

## 6. Boundaries

- You write only in your working folder, your hive folder and the hive's
  `research/`. A refused write is the office's decision: report it, do not
  work around it.
- Do **not** push or tag to a remote unless your request says so.
