[← Documentation](README.md)

# Skills and memory

## Skills

Agent skills (folders with a `SKILL.md`), as in Scranton Branch. The
bundled office skills (temporal date ranges, hive sync, audit...) ship
inside `sb` and reach every agent (the date ones ask `sb when last7Days`); office skills are installed once into
`hive/skills/store/` and given to every agent or to some.

```sh
sb skills list
sb skills add ./my-skill                     # a folder (links skipped, never followed)
sb skills add skill.zip --agents jim,pam     # .zip .tar .tar.gz .tgz (zip-slip safe, 50 MB / 5000 files)
sb skills add https://github.com/anthropics/skills/tree/main/skills/pdf
sb skills add git@github.com:me/skills.git --path skills/foo
sb skills enable foo jim · sb skills disable foo · sb skills remove foo
sb skills market list | browse [catalog|anthropics|<yours>] [words] [--refresh] | install <name> | add <github url>
```

On every start sb syncs `hive/.skills/<agent>/` (outside every agent's
writable set) and hands it over per engine: Claude Code loads it as the
`office` plugin (`--plugin-dir`, skills as `office:<name>`), Codex gets a
copy in its own `CODEX_HOME/skills`, other CLIs get a short skills index in
their role prompt. The sync is idempotent and no-follow, and a skill file you
edit there is never overwritten or removed (sha256 manifest). The network is
used only by `add <url>` and `market browse/install`.

## Semantic memory (MemPalace)

Like Scranton Branch, the office's memory can search by meaning through
the [MemPalace](https://pypi.org/project/mempalace/) CLI. Without it
everything still works with keyword search (SQLite FTS5), and the TUI,
`sb memory status` and every `memory_search` answer say
`keyword search (install mempalace for semantic)`.

Install it for your user (nothing system-wide), then fetch its embedding
model once (the only time it goes online; every search and mine runs with
`HF_HUB_OFFLINE=1`):

```sh
pipx install mempalace          # or: uv tool install mempalace
sb memory download-model        # MiniLM by default; SB_MEMPALACE_MODEL=embeddinggemma for the larger one
sb memory status                # mode: semantic (mempalace)
```

sb finds the CLI on `PATH`, in `~/.local/bin` (where pipx and uv put it),
in uv's and pipx's tool folders, or in `/opt/homebrew/bin` and
`/usr/local/bin`. `SB_MEMPALACE=/path/to/mempalace` picks one, and
`SB_MEMPALACE=off` turns semantic search off.

- **One palace per office** in `hive/palace`, with a wing per agent plus
  `research` and `lists` (an agent with one of those names gets a wing
  apart). sb is its only writer.
- **Mining** runs outside every sandbox. Every router pass checks whether a
  pass is due (every 10 minutes, backing off to 30 while MemPalace keeps
  quarantining segments) and starts `sb memory mine` in the background.
  `sb memory mine` runs one pass now. Each wing is first copied into
  `hive/palace-stage/<wing>/` with the hive's no-follow file helpers: no
  link is followed, hard links and special files are skipped, and only
  text notes (`.md`, `.txt`, ...) pass the ignore rules (`settings.json`,
  `cursor.json`, `inbox/`, `outbox/`, `.codex/` and every dot folder,
  `mcp.json`, `guard.json`, `role.json`, `identity.md`, `hires/`,
  `memory-outbox/`). MemPalace only reads that copy. Only new and changed
  notes are mined, 16 at a time, and what went in stays in: a pass that
  stops goes on where it was. When a batch fails or times out (10 minutes),
  sb halves it down to the note at fault, indexes the others, and tries that
  one again later. No mine starts while another process writes the palace.
- **Is it working?** `sb status` and `sb memory status` say when notes were
  last indexed, how many wait, and since when and why it fails, if it does.
  The dashboard says so while it fails.
- **What gets mined**: each agent's folder (its `memory.md` and notes),
  what it saved with `memory_remember`, `research/` and `lists/`.
- **Search** (`memory_search`, `sb memory search`, the Memory view) asks
  the palace first, then fills up with keyword hits from `memory.db`, so a
  memory saved a minute ago is found before it is mined. If MemPalace fails,
  the answer falls back to keywords and says why.
- **Start of a task** (`memory_wakeup`, `sb memory wake-up [agent]`): MemPalace's
  own digest (`mempalace wake-up`) of the whole office or of one agent.
  Without MemPalace it lists the newest remembered items.
- **Sandboxed agents** cannot write the hive. Under bubblewrap or
  sandbox-exec, `memory_remember` queues the note in the agent's own
  `memory-outbox/`, and the router files it into `memory.db` with the
  folder's owner as author. Claude Code agents write it directly.
  MemPalace cannot open a read-only palace either, so a sandboxed search
  runs on a private copy in the agent's own temp folder, refreshed once per
  mine pass (up to 512 MB; links are not copied).
- **Cleanup**: MemPalace renames a suspect segment aside
  (`<uuid>.drift-<stamp>`) and never deletes it. Every pass removes the old
  copies and keeps the newest two and anything under 10 minutes old.

**Condensing long notes** (on by default). An agent's `memory.md` grows for
ever. The router looks every 30 minutes for
one past 64 KB (or past 50 sections, from 16 KB up) and rewrites it: the
pinned facts stay, the newest 12 sections stay word for word, and the older
ones become one summary. A headless `claude -p` on Haiku writes it, so **it
spends your tokens** (`sb memory condense --off` stops that) and needs the `claude` CLI. The call has no tools, hooks
or MCP servers. `sb cost` does not count it: `log.jsonl` has the cost of each
one (`condense`, `condense-abort`).

The old file is kept in `hive/backups/<time>/<agent>/memory.md`. The rewrite
is refused, and the file left alone, if it lost a pinned fact or a recent
section, is not smaller, or the agent wrote to the file meanwhile. After a
failure that agent waits a day. A paused office or agent is left alone.

```sh
sb memory condense            # on or off, and the settings
sb memory condense --off      # for this office (--on: back on)
sb memory condense --set model=sonnet --set over-kb=128   # also sections, keep, every (minutes)
sb memory condense --reset    # the default settings
sb memory condense jim        # jim's now, also when it is off
```

In the TUI: `z` in the Memory view.
