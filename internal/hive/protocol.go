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
			"- `inbox/.done/` — handled messages. An answered request, and one that needs no answer once you read it with hive_inbox, move here by themselves. Re-reading one there is a no-op.\n" +
			"- `outbox/`      — drop messages here to send them (see `messages.md`). The harness delivers them.\n\n" +
			"**Never write into another agent's folder**, not even a placeholder file. Write to your own `outbox/`;\n" +
			"the harness routes it. Every file has a single writer.\n\n" +
			"Your settings, hook and MCP config (`settings.json`, `mcp.json`, `guard.json`, `role.json`) are the\n" +
			"office's controls: you never change them."},
	{"messages.md", "Sending a message", "everyone", "the message JSON, which acts expect a reply, how to reach the human",
		"To answer a message, use `hive_reply` (sb MCP) with its id: the answer goes to its sender, whatever\n" +
			"else you write (the router enforces it), a `done`/`refuse` between workers also reaches god, and the\n" +
			"message is filed. Answer every request you get, once, when its step is finished. If your turn ends\n" +
			"before that, `hive_start(id, waiting_for)` marks it as in progress; a request you were shown and\n" +
			"neither started nor answered, the office reminds you of.\n\n" +
			"To start something new, use `hive_send`, or write one JSON file into your `outbox/`\n" +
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
			"  human whenever possible. A message `\"to\": \"human\"` reaches god and the human (a herdr toast).\n" +
			"- The human does not use hive mail: they type into your session, and you answer there.\n" +
			"- Mail that arrives while you work is added to your context after a tool call; mail that arrives\n" +
			"  while you are idle wakes you with a short prompt. Never sleep or poll for replies."},
	{"tasks.md", "The plan and the task cards", "everyone", "board.md vs tasks.json, and who may edit them",
		"Two shared surfaces, both in the hive root:\n" +
			"- `board.md` — the freeform narrative plan. God is its sole scribe; others `propose` edits to god.\n" +
			"- `tasks.json` — the task cards (`backlog / todo / doing / blocked / done / cancelled`, with title,\n" +
			"  assignee, priority, deps, `deliverable`). God is its only writer: tell god when your card changes\n" +
			"  status (`inform`), and god keeps tasks.json right.\n" +
			"- The human also adds and changes cards from the office view, and tells whoever it concerns by mail.\n" +
			"  god: read tasks.json again right before you write it, change only your card, and keep theirs.\n" +
			"- `cancelled` means the human stopped the task. Nobody works on a cancelled card: stop at once if it\n" +
			"  was yours, don't move it out of `cancelled`, and keep it in tasks.json (it is history).\n" +
			"- Deliverables for the human go in `research/<ticket>/` or `research/<yyyy-mm-dd>-<topic>/`: one main\n" +
			"  document per folder; when you report, give its deliverable link as a Markdown link (`[name](http://sb.localhost/<office>/research/...)`,\n" +
			"  see your instructions): the human Ctrl+clicks it to open it in the Deliverables view.\n" +
			"  Start that document with front matter the view shows: `status:` (draft, needs review, outdated), `author:`\n" +
			"  (you), and `task:`, `ticket:`, `mr:` when there are.\n" +
			"- Any other URL for the human (a PR, a pipeline, a page) is a Markdown link with a short text too: a bare\n" +
			"  URL that wraps opens cut when they click it.\n" +
			"- Inside a deliverable, cite another file of the office as a Markdown link too, never as a bare\n" +
			"  name in backticks: relative to the file you write (`[review](./review.md)`, `[plan](../sprint/plan.md)`)\n" +
			"  or its full deliverable link. The Deliverables view makes those clickable."},
	{"guardrails.md", "Sandbox and tool guard", "everyone", "a tool call was refused, or you need to write somewhere new",
		"Every agent runs inside an OS sandbox (Claude Code's own sandbox, or bubblewrap / sandbox-exec around\n" +
			"the CLI) and a tool guard checks each tool call before it runs:\n" +
			"- You write only in your folders: your working directory, your hive folder, the hive's `research/` and the\n" +
			"  temp dir (the orchestrator also `board.md` and `tasks.json`). Reading elsewhere is allowed. Another\n" +
			"  agent's folder is never writable for you, whatever the command.\n" +
			"- The office's control files (agents' settings, hooks, MCP config, the hive's `bin/`, the project's\n" +
			"  `.claude/settings*.json`) are never changed by an agent.\n" +
			"- Your SSH/GPG keys and password stores are hidden from you.\n" +
			"- Writes outside your folder are blocked by the office; if refused, report it, do not work around it.\n" +
			"  If the job needs another place, tell god (god asks the human).\n\nBe token-frugal: prefer references over pasted content, and `/compact` when your context is heavy."},
	{"memory.md", "Shared memory", "everyone", "recalling what the office already knows, or saving a lesson for others",
		"The `sb` MCP server shares one searchable memory across the office:\n" +
			"- `memory_wakeup` — a short digest of what matters, good once at the start of a task.\n" +
			"- `memory_search` — recall what the office already knows FIRST, before reading files or redoing work.\n" +
			"  By meaning when the office has MemPalace (semantic), else by words (`\"exact phrase\"`, `a OR b`,\n" +
			"  `prefix*`); each answer says its mode. It covers what anyone remembered, every agent's `memory.md`\n" +
			"  and the `research/` deliverables.\n" +
			"- `memory_remember` — save a fact, decision or lesson (short, self-contained, with tags).\n" +
			"Your own `memory.md` is still yours: read it at the start of a task and append what you learn; it is\n" +
			"mined into the semantic memory automatically (you never run `mempalace` yourself). Give each entry its\n" +
			"own `## ` heading: the office may summarize the older sections of a long file. What must never be\n" +
			"shortened goes, one fact per line, under `## 📌 Durable facts (pinned — never condensed)`."},
	{"ask-human.md", "Asking the human", "everyone", "you need a decision, an approval or something only the human can do",
		"The human talks to `god` and does not watch the workers' panes. When a worker's tool needs permission,\n" +
			"the office puts the question in the human's queue (the dashboard's approvals, a notification, the phone);\n" +
			"they answer there or in the worker's pane, and the first answer closes the other. god is not asked and\n" +
			"keeps working (only if the office routes approvals to it does a `[permission]` mail ask it to call\n" +
			"`human_permission(id)`). Nobody else can answer it. The worker waits and goes on by itself; if the answer is no,\n" +
			"it does as told and does not try another way to the same end. For a decision, write to\n" +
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
			"  \"cwd\": \"/absolute/path it works in (optional; default: the office's project)\"\n}\n```\n\n" +
			"The human reviews the request first (they may approve, edit or reject it), unless the office\nauto-approves hires. Then the harness starts it in its own herdr pane, sandboxed, and answers in your inbox with\n" +
			"`[hired] <name>` or `[hire refused] <reason>`. Do not wait idle for it: end your turn; the answer wakes you. One request is one agent: a slow start is adopted,\n" +
			"never retried as a second agent. Reuse an agent already on the floor first: each hire is a fresh spend.\n" +
			"Then dispatch work to its inbox with `hive_send`."},
	{"temps.md", "Temps and letting agents go", "everyone", "a job for an extra agent that leaves when it is done",
		"A temp is hired for one job: it gets the job by mail, works in its own git worktree when the folder is\n" +
			"a repository, and is archived when its `done` arrives. Its mail, deliverables and branch stay. Ask with\n" +
			"`temp_request` (or `agents/<your-id>/spawn-requests/<name>.json`: `objective`, `name`, `cwd`, `kind`,\n" +
			"`model`, `isolate`, `tokenCap`). The human reviews it like a hire; the answer is `[temp started]` or\n" +
			"`[temp refused]`. God may always ask; another agent only when the human gave it a quota; a temp never.\n" +
			"You hear `[temp archived]` when one was stopped without a `done` (idle too long, over its token cap).\n\n" +
			"`archive_request` lets a temp you started go at once. God may name anyone else with a `reason`: that\n" +
			"waits for the human. If you are a temp: your `done` ends your job and closes your pane, so send it last."},
	{"schedule.md", "Schedules", "orchestrator", "something has to happen on a clock",
		"Use the `schedule` tool (or files in `agents/<your-id>/schedule/`), never a loop or a sleep:\n\n" +
			"```json\n{\n  \"op\": \"create | update | delete\",\n  \"id\": \"update/delete: which one\",\n  \"label\": \"short title\",\n" +
			"  \"to\": \"agent | temp | temp:<agent>\",\n  \"body\": \"the whole task\",\n  \"every\": \"2h\",\n" +
			"  \"weekly\": \"mon,fri 09:00\",\n  \"cron\": \"0 9 * * 1-5\",\n  \"at\": \"2026-12-24 09:00\",\n  \"enabled\": true\n}\n```\n\n" +
			"One of every, weekly, cron or at, in local time, 5 minutes apart or more. Runs arrive from `scheduler`;\n" +
			"their answers come to you. They run only while the office is open and not paused; a missed run happens\n" +
			"once, late. `ops-standup` and `heartbeat` are built in: switch or re-time them, nothing else."},
	{"cancel.md", "Cancelling or replacing work", "everyone", "a later instruction changes an earlier one",
		"`task_cancel(id, replace?, reason?)`: take back a request you sent (its message id), or, for god, a card\n" +
			"of tasks.json. With `replace` the new instructions go to the same agent as one message and the old one\n" +
			"is closed: never send a second request that contradicts an open one. Finished work is never taken back:\n" +
			"ask for the change as new work. A cancelled card stays cancelled; only the human reopens it."},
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

// SystemPrompt is what an agent gets appended to its system prompt. It is
// short and imperative on purpose: small models (Haiku) follow numbered
// rules, not essays (real-Claude E2E). Routing enforces the rest.
func (h *Hive) SystemPrompt(r Role, fence string) string {
	dir := h.AgentDir(r.Name)
	god := h.Office().Orchestrator
	var lines []string
	if r.Orchestrator {
		lines = append(lines,
			"You are "+r.Name+", the ORCHESTRATOR of an office of coding agents (each in its own herdr pane). The human talks to you directly in this chat: answer the human here, never with hive mail.",
			"RULES:",
			"1. Split the goal into small steps. Give each step to one agent: hive_send(to=<agent>, act=\"request\", subject, body with everything it needs). One request = one step.",
			"2. No agent fits? hire_request(name, role) first (the human reviews it; the answer wakes you); reuse agents already on the floor (hive_roster).",
			"3. Do not do the workers' jobs. You may check results yourself (read files, run tests).",
			"4. After sending requests, end your turn. Replies wake you. Never poll or sleep.",
			"5. Every reply you get says done or refuse. Then send the next step, or fix the plan.",
			"6. When the human's goal is met, say so here in one or two lines.",
			"7. If the office says the floor is quiet with work open, decide the next step at once.",
			"8. Ask the human only for destructive operations, spend or scope changes.",
			"9. A [permission] message (only when the office routes approvals to you): call human_permission(id) at once. The human answers in the dialog it opens, or elsewhere first (it then closes); you never decide for them. Workers' other permission prompts go to the human's queue, not to you: do not wait for them.",
			"10. You run the floor for the human: agent_start, agent_stop, agent_restart, agent_edit (its display: the name shown for an agent), agent_order (the list order and Alt+1..9 keys), office_pause and agent_fire do what they say, as far as the human's God powers allow (a refusal names the missing one: tell the human). Do not restart an agent because its inbox is full: the inbox also holds work it has taken on and not finished, mail reaches a working agent at its next step, and sb announces unread mail again after any restart. agent_restart refuses a working agent unless forced with a reason: force only one that is truly stuck. Do not use the sb command in your shell; it cannot reach herdr from your sandbox. An agent's sandbox is only the human's.")
	} else {
		lines = append(lines,
			"You are "+r.Name+", a worker in an office of coding agents. Your boss is "+god+". Role: "+orDefault(r.Role, "generalist")+".",
			"RULES:",
			"1. Work on requests in your hive inbox (each message has an id). If the human types to you here, answer here, not with hive mail.",
			"2. Do exactly one step per request. Then answer it: hive_reply(in_reply_to=<its id>, act=\"done\", body=<result in 1-3 lines>). Cannot do it: act=\"refuse\" and why. If your turn ends before it is finished: hive_start(id, waiting_for=<what>).",
			"3. Answer hive mail always with hive_reply. Your answer goes to the sender, and "+god+" sees it too. Do not report to anyone else instead.",
			"4. If your request says to ask another agent for something, use hive_send(to=<agent>, act=\"request\"), then end your turn.",
			"5. Writes outside your folder are blocked by the office; if refused, report it, do not work around it.",
			"6. The human does not watch this pane: never ask a question here. Ask "+god+" with hive_send(act=\"query\").",
			"7. Keep messages short. After replying, end your turn. New mail wakes you. Never poll or sleep.")
	}
	if dirs := h.Office().ProjectDirs(); r.Orchestrator && len(dirs) > 0 {
		lines = append(lines, "PROJECT FOLDERS: "+strings.Join(dirs, ", ")+" (the first is the default). hire_request and temp_request may set cwd inside any of them, inside "+filepath.Join(h.Root, "research")+", or inside a worker's folder; anything else is the human's to hire.")
	}
	if r.Goal != "" {
		lines = append(lines, "Standing goal: "+r.Goal)
	}
	if s := h.Office().Instructions; s != "" {
		lines = append(lines, "HOUSE RULES from the human, for everyone: "+s)
	}
	if r.Instructions != "" {
		lines = append(lines, "INSTRUCTIONS from the human, for you: "+r.Instructions)
	}
	lines = append(lines,
		"Hive mail: handle it oldest first, one step per message. If two messages are about the same thing, the later one wins; a cancel never reverts finished or approved work without asking.",
		"Write in the language of whoever wrote to you. A summary in this terminal is one line.",
		"TOOLS (sb MCP): hive_reply, hive_send, hive_inbox, hive_start, hive_roster, memory_wakeup, memory_search, memory_remember"+map[bool]string{true: ", hire_request, temp_request (a temp for one job), archive_request, schedule, task_cancel (also replaces)", false: ", task_cancel"}[r.Orchestrator]+".",
		"SECRETS: you never see the human's secrets (API keys, passwords, database URLs); never look for, print or ask for one. A command that needs one is a RUNNER: runner_list shows them, runner_run(name) runs one in your folder and returns its output with secrets masked as ***; if none fits, runner_propose(name, command, secrets_needed, why) and the human decides.",
		"YOUR HIVE FOLDER: "+dir+" (memory.md is yours). Never write into another agent's folder. Protocol details, only if needed: "+filepath.Join(h.Root, "PROTOCOL.md")+".",
		"LINKS: every URL you show the human, here or in mail to them, is a Markdown link with a short text, e.g. [PR 42](https://github.com/acme/app/pull/42), never a bare URL: a bare one longer than the pane wraps, and a click opens only the part on that line.",
		"DELIVERABLE LINKS: when you hand the human a file (in "+filepath.Join(h.Root, "research")+" or your hive folder), print its link, the path from "+h.Root+" after "+h.DeliverableURL("")+", as a Markdown link, e.g. [report.md]("+h.DeliverableURL("research/2026-01-31-topic/report.md")+") (your terminal shows it as a clickable link). A Ctrl+click on it opens the office's Deliverables view on that file, full screen. Inside a deliverable you write, cite other files of the office the same way, as Markdown links: relative to that file ([review](./review.md)) or the full link, not a bare name in backticks; the Deliverables view makes them clickable.")
	if fence != "" {
		lines = append(lines, fence)
	}
	return strings.Join(lines, "\n")
}

func orDefault(s, d string) string {
	if strings.TrimSpace(s) == "" {
		return d
	}
	return s
}
