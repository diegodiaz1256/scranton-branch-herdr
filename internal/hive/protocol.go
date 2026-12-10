package hive

import (
	"os"
	"path/filepath"
	"strings"
)

// The agent-facing protocol, reused from Scranton Branch's protocolDocs.ts
// and adapted to herdr: the roster is herdr's agent list, waking is
// herdr's agent.prompt, the human answers through the agent's own session.

const generatedNotice = "<!-- Generated and managed by scranton-branch-herdr (sb). Local edits may be replaced. -->"

type protocolDoc struct {
	file, title, who, when, body string
}

var protocolDocs = []protocolDoc{
	{"workspace.md", "Your workspace", "everyone", "what is in your own folder, and what you may write",
		"Your folder is `agents/<your-id>/` in the hive (your id is your herdr agent name):\n" +
			"- `identity.md`  — who you are (read-only; the harness writes it).\n" +
			"- `memory.md`    — your long-term memory. Read it at the start of a task; append to it as you learn.\n" +
			"- `inbox/`       — messages addressed to you. Read them at the start of a task.\n" +
			"- `inbox/.done/` — move a message here once you've handled it. Re-reading one there is a no-op.\n" +
			"- `outbox/`      — drop messages here to send them (see `messages.md`). The harness delivers them.\n\n" +
			"**Never write into another agent's folder**, not even a placeholder file. Write to your own `outbox/`;\n" +
			"the harness routes it. Every file has a single writer.\n\n" +
			"Your settings, hook and MCP config (`settings.json`, `mcp.json`, `guard.json`, `role.json`) are the\n" +
			"office's controls: you never change them."},
	{"messages.md", "Sending a message", "everyone", "the message JSON, which acts expect a reply, how to reach the human",
		"Use the `hive_send` tool of the `sb` MCP server, or write one JSON file into your `outbox/`\n" +
			"(any filename ending in `.json`):\n\n```json\n{\n  \"to\": \"<agent-id> | god | broadcast\",\n" +
			"  \"act\": \"request | inform | propose | query | agree | refuse | done\",\n  \"subject\": \"one-line summary\",\n" +
			"  \"body\": \"the details\",\n  \"conversation\": \"carry this across a thread (optional)\",\n" +
			"  \"in_reply_to\": \"<message id you're replying to> (optional)\"\n}\n```\n\n" +
			"The harness fills in `id`, `from`, `hops`, and timestamps. An `id` or `from` you write is replaced\n" +
			"(your `id` travels as `agent_id_hint`). Ids are minted in order: messages from one sender always\n" +
			"arrive in the order they were sent.\n\n" +
			"- Only `request`, `query` and `propose` expect a reply. `inform` and `done` are terminal — don't\n" +
			"  reply to them, or two agents loop forever.\n" +
			"- When several messages are about the same thing, the later one wins. A cancel never reverts work\n" +
			"  that is already finished or approved without asking the sender first.\n" +
			"- For anything ambiguous, cross-cutting, or needing sign-off, message `god`, who answers for the\n" +
			"  human whenever possible. A message `\"to\": \"human\"` is routed to god too.\n" +
			"- Mail that arrives while you work is added to your context after a tool call; mail that arrives\n" +
			"  while you are idle wakes you with a short prompt. Never sleep or poll for replies."},
	{"tasks.md", "The plan and the task cards", "everyone", "board.md vs tasks.json, and who may edit them",
		"Two shared surfaces, both in the hive root:\n" +
			"- `board.md` — the freeform narrative plan. God is its sole scribe; others `propose` edits to god.\n" +
			"- `tasks.json` — the task cards (`backlog / todo / doing / blocked / done / cancelled`, with title,\n" +
			"  assignee, priority, deps, `deliverable`). God is its only writer: tell god when your card changes\n" +
			"  status (`inform`), and god keeps tasks.json right.\n" +
			"- `cancelled` means the human stopped the task. Nobody works on a cancelled card: stop at once if it\n" +
			"  was yours, don't move it out of `cancelled`, and keep it in tasks.json (it is history).\n" +
			"- Deliverables for the human go in `research/<ticket>/` or `research/<yyyy-mm-dd>-<topic>/`: one main\n" +
			"  document per folder; say the path when you report."},
	{"guardrails.md", "Sandbox and tool guard", "everyone", "a tool call was refused, or you need to write somewhere new",
		"Every agent runs inside an OS sandbox (Claude Code's own sandbox, or bubblewrap / sandbox-exec around\n" +
			"the CLI) and a tool guard checks each tool call before it runs:\n" +
			"- You write only in your folders: your working directory, your hive folder, the hive's `research/` and the\n" +
			"  temp dir (the orchestrator also `board.md` and `tasks.json`). Reading elsewhere is allowed. Another\n" +
			"  agent's folder is never writable for you, whatever the command.\n" +
			"- The office's control files (agents' settings, hooks, MCP config, the hive's `bin/`, the project's\n" +
			"  `.claude/settings*.json`) are never changed by an agent.\n" +
			"- Your SSH/GPG keys and password stores are hidden from you.\n" +
			"- A refusal says why. Don't try to get around it: if the job needs another place, tell god (god asks\n" +
			"  the human).\n\nBe token-frugal: prefer references over pasted content, and `/compact` when your context is heavy."},
	{"memory.md", "Shared memory", "everyone", "recalling what the office already knows, or saving a lesson for others",
		"The `sb` MCP server shares one searchable memory (SQLite full-text) across the office:\n" +
			"- `memory_remember` — save a fact, decision or lesson (short, self-contained, with tags).\n" +
			"- `memory_search` — find what anyone saved, by words (`\"exact phrase\"`, `a OR b`, `prefix*`).\n" +
			"Your own `memory.md` is still yours: read it at the start of a task and append what you learn."},
	{"ask-human.md", "Asking the human", "everyone", "you need a decision, an approval or something only the human can do",
		"There is no separate approval queue. A tool that needs permission prompts in your own session: herdr\n" +
			"shows your pane as **blocked** and notifies the human, who answers there. For a decision, write to\n" +
			"`god` (`act: query`); god answers when it can and asks the human only for critical calls (spend,\n" +
			"destructive operations, scope changes). Never sit waiting: move on and pick the answer up from your inbox."},
	{"fleet.md", "Watching the floor", "orchestrator", "who is doing what, live state",
		"- `hive_roster` (sb MCP) — every hive agent with its herdr state (idle, working, blocked, done),\n" +
			"  role, engine and inbox backlog. herdr's own agent list is the source of truth.\n" +
			"- `log.jsonl` — the event feed (routed mail, hires, refusals).\n" +
			"- One agent in depth: its `agents/<id>/memory.md` and `inbox/`, or send it a `query`."},
	{"hire.md", "Hiring an agent", "orchestrator", "the job needs a specialist that is not on the floor",
		"Use the `hire_request` tool of the `sb` MCP server (or write `agents/<your-id>/hires/<name>.json`):\n\n" +
			"```json\n{\n  \"name\": \"herdr agent name: [a-z][a-z0-9_-]{0,31} (required, unique)\",\n" +
			"  \"role\": \"one-line role\",\n  \"goal\": \"the standing mission (optional)\",\n" +
			"  \"kind\": \"claude (default) | codex | gemini | opencode | pi | ...\",\n" +
			"  \"cwd\": \"/absolute/path it works in (optional; default: yours)\"\n}\n```\n\n" +
			"The harness starts it in its own herdr pane, sandboxed, and answers in your inbox with\n" +
			"`[hired] <name>` or `[hire refused] <reason>`. One request is one agent: a slow start is adopted,\n" +
			"never retried as a second agent. Reuse an agent already on the floor first: each hire is a fresh spend.\n" +
			"Then dispatch work to its inbox with `hive_send`."},
}

func renderProtocolIndex() string {
	var b strings.Builder
	b.WriteString(generatedNotice + "\n\n# Hive protocol — index\n\n")
	b.WriteString("You are one of several agents (Claude Code, Codex, Gemini…) sharing this office, each in its own\n" +
		"herdr pane. Coordination is file-based: the harness is the only thing that moves messages between agents.\n\n" +
		"**Open only the topic you need.** Each file below is short and stands alone.\n\n## Every agent\n")
	for _, d := range protocolDocs {
		if d.who == "everyone" {
			b.WriteString("- `protocol/" + d.file + "` — " + d.when + ".\n")
		}
	}
	b.WriteString("\n## Orchestrator (god) only\n")
	for _, d := range protocolDocs {
		if d.who == "orchestrator" {
			b.WriteString("- `protocol/" + d.file + "` — " + d.when + ".\n")
		}
	}
	b.WriteString("\n## Where things are — don't search for them\n" +
		"- `agents/<your-id>/` — your folder (`protocol/workspace.md`).\n" +
		"- `board.md`, `tasks.json` — the plan and the task cards.\n" +
		"- `log.jsonl` — the event feed.\n" +
		"- `research/` — deliverables for the human.\n\n" +
		"Never hunt for office files or tools across the disk. If something is not here, in your folder, your\n" +
		"working directory or your prompt, it does not exist for you: ask `god` (god asks the human) instead.\n")
	return b.String()
}

func renderProtocolDoc(d protocolDoc) string {
	who := "every agent"
	if d.who == "orchestrator" {
		who = "the orchestrator (god)"
	}
	return generatedNotice + "\n\n# " + d.title + "\n\n_For: " + who + "._\n\n" + d.body + "\n"
}

func (h *Hive) writeProtocol() {
	_ = os.WriteFile(filepath.Join(h.Root, "PROTOCOL.md"), []byte(renderProtocolIndex()), 0o644)
	for _, d := range protocolDocs {
		_ = os.WriteFile(filepath.Join(h.Root, "protocol", d.file), []byte(renderProtocolDoc(d)), 0o644)
	}
}

// SystemPrompt is what an agent gets appended to its system prompt
// (Scranton Branch's injectedPrompt, reduced to what applies here).
func (h *Hive) SystemPrompt(r Role, fence string) string {
	dir := h.AgentDir(r.Name)
	var lines []string
	if r.Orchestrator {
		lines = append(lines,
			"You are the ORCHESTRATOR (\"god\") of a team of coding agents running in herdr panes. You run the floor: "+
				"break the human's goals into tasks, route each to the right agent with a self-contained spec, hire "+
				"specialists when nobody fits, answer routine questions yourself and escalate only critical calls "+
				"(destructive operations, spend, scope changes) to the human. You are the only scribe of board.md and tasks.json.")
	} else {
		lines = append(lines, "You are \""+r.Name+"\", an agent in a team of coding agents coordinated through a shared hive. Role: "+orDefault(r.Role, "generalist")+".")
	}
	if r.Goal != "" {
		lines = append(lines, "Standing goal: "+r.Goal)
	}
	lines = append(lines,
		"HIVE: "+h.Root+" (read "+filepath.Join(h.Root, "PROTOCOL.md")+" once; open only the protocol topic you need).",
		"YOUR FOLDER: "+dir+" — identity.md, memory.md (read at task start, append lessons), inbox/ (your mail; move handled ones to inbox/.done/), outbox/.",
		"MESSAGES: use the sb MCP tools (hive_send, hive_inbox, hive_done, hive_roster) or write ONE JSON per message into "+filepath.Join(dir, "outbox")+". NEVER write into another agent's folder.",
		"Mail that arrives while you work is added to your context; mail that arrives while you are idle wakes you. Messages are listed oldest first; a later one on the same matter wins, and a cancel never reverts finished or approved work without asking.",
		"SHARED MEMORY: memory_remember / memory_search (sb MCP).",
	)
	if r.Orchestrator {
		lines = append(lines, "HIRING: hire_request (sb MCP) starts a new sandboxed agent in its own pane; see protocol/hire.md. ROSTER: hive_roster.")
	}
	if fence != "" {
		lines = append(lines, fence)
	}
	lines = append(lines, "Env vars available to you: SB_AGENT, SB_HIVE, SB_AGENT_DIR.")
	return strings.Join(lines, "\n")
}

func orDefault(s, d string) string {
	if strings.TrimSpace(s) == "" {
		return d
	}
	return s
}
