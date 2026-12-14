---
name: md-hive-sync
version: 1.1.0
description: |
  Scranton Branch hive sync: runs the start-of-task hive steps. Reads
  memory.md, searches the shared memory, handles unread hive mail, and reminds
  you to record durable facts before ending.
  Use when asked to "sync with the hive", "check my inbox", "hive status",
  or "hive sync". (scranton-branch)
allowed-tools:
  - Read
  - Bash
  - mcp__sb__hive_inbox
  - mcp__sb__hive_reply
  - mcp__sb__hive_done
  - mcp__sb__memory_wakeup
  - mcp__sb__memory_search
  - mcp__sb__memory_remember
---

## Hive Sync

Run the hive start-of-task steps:

1. **Read memory.** Read `$AGENT_DIR/memory.md` for what you learned in prior
   sessions. Then call `memory_wakeup` for a digest of what the office knows,
   and `memory_search` with the task's topic for the details.

2. **Check mail.** Call `hive_inbox`. Take the messages oldest first; when two
   are about the same thing, the later one wins. For each one:
   - a request, query or proposal: do its step, then answer it with
     `hive_reply` (that files it);
   - anything else: read it and file it with `hive_done`.

   Without the hive tools, read the files in `$AGENT_DIR/inbox/` and move each
   handled one into `$AGENT_DIR/inbox/.done/`.

3. **Report.** Say in a few lines what you found in memory and in the mail,
   and which work is yours now.

4. **Before you finish**, append durable facts, decisions and outcomes to
   `$AGENT_DIR/memory.md`, and save with `memory_remember` what other agents
   should know.
