[← Documentation](README.md)

# Cost, the breaker and usage limits

**Cost.** `sb hook claude` reads the agent's session
transcript (`transcript_path` from the hook payload) incrementally on
Stop, SubagentStop and at most every 10 s on PostToolUse. It prices each
assistant message by its own model, counts a message written as several
lines once, and stores the totals per agent, day (local) and model in
`hive/cost.db` (pure Go SQLite). The read cursor moves in the same
transaction, so a line is never counted twice. The transcript is read
only below `~/.claude/projects` (or `$CLAUDE_CONFIG_DIR/projects`), never
through a link. Prices live in `internal/cost/pricing.json` (ported from
Scranton Branch's `pricing.ts`): ordered regexp rules, first match wins.
To change a price without rebuilding, put rules of the same shape in
`hive/pricing.json`. They are tried first.

```sh
sb cost                  # this office, per agent, all time
sb cost --today          # today only
sb cost --office         # one line per office of this herdr session
sb cost --json
```

**Codex and Gemini** agents are counted from their own session files:

- Codex: the rollouts in `agents/<name>/.codex/sessions` (the
  `token_usage_record` lines, or `token_count` in versions before 0.160).
- Gemini CLI 0.40 or later: `~/.gemini/tmp/<project>/chats/*.jsonl`
  (`tokens` of each message). Older versions wrote another format, which is
  not read.

These CLIs run whole inside the OS sandbox, hooks included, and the ledger
is read-only there. So the router reads the session from outside, at each
agent state change, and halts the agent when a cap is reached. The budget
note at 80 % does not reach them.

Their prices are the published API list prices, also for an agent that runs
on a subscription. A model without a published price (or with a name that
`pricing.json` does not know) keeps its tokens, costs $0 and is named under
the table of `sb cost`; `token_cap` still holds it. Every other CLI has no
cost here: its session format is not confirmed.

**Breaker** (`breaker.ts`). It runs in each agent's own hook, so it needs
no daemon. The first step is a steer: a note added to the running turn.
The second step is a halt:

- the turn stops (`continue: false`);
- every tool call is refused;
- prompts are blocked;
- nudges and the human's queued chat wait;
- you get a toast.

`sb limits reset <agent>` (or `--all`) lifts the halt. It also gives the
agent a fresh allowance for the rest of the day: the caps count again from
the reset. Caps are off unless you set them in `office.json`, with `sb
limits set <key> <value>` or by hand (while a hand edit is not valid JSON,
the last good settings stay in force and `sb limits` says so):

| Key | Default | Meaning |
|---|---|---|
| `cost_cap_usd` | 0 (off) | What one agent may spend per day, in USD |
| `office_cap_usd` | 0 (off) | What the whole office may spend per day; past it every agent halts |
| `token_cap` | 0 (off) | Work tokens (input + output + cache writes, not cache reads) per agent per day |
| `cap_warn_pct` | 80 | A cap steers at this percent, halts at 100 |
| `runaway_repeat` | 8 | The same tool call with the same input N times in a row steers; 2N halts. Negative: off |
| `runaway_tool_calls` | 0 (off) | N tool calls without progress (no file written, no hive message, no human prompt) steers; 2N halts |
| `limit_wait_secs` | 900 / 120 | How long a limit without a reset time pauses nudges (usage limit / 429 or overload) |
| `error_storm` | 5 | N API errors (not usage limits: transcript error records and `StopFailure` hooks) within `error_window_secs` (300) trip the signal breaker. Negative: off |
| `token_velocity_per_min` | 0 (off) | More work tokens a minute than this (over the last 5 minutes) trips it |
| `no_progress_mins` | 0 (off) | This long without a file written, a hive message or a human prompt while spending trips it; a newer file in the agent's folder or worktree (a shell wrote it) counts as progress |
| `breaker_ladder` | `steer` | How far a signal trip climbs, one step per `ladder_step_secs` (120) while it holds: `steer` (warn, then a note in the turn), `halt` (then a halt, as a cap) or `stop` (then the router closes its pane) |

Every step of a signal trip is logged (`breaker-trip`), toasted, kept per
agent and shown at the bottom of Cost / Limits and in `sb limits`; a signal
that clears resets the ladder, and `sb limits reset` clears it too.

`sb limits` lists the caps and each agent's spend today and state.

**Provider usage limits.** Before the router types any automatic text (an
inbox nudge or a stall ping) into an idle agent, it checks two places:

- the agent's transcript, for new API error records;
- the last lines of its pane, with herdr `pane.read`.

It looks for a Claude Code limit stop: "You've hit your session limit ·
resets 3pm", "5-hour limit reached", "Usage limit reached · continuing
automatically at…", "/rate-limit-options to re-arm". It also looks for a
429, an overload, or the limit texts of Codex and Gemini. When it finds
one, the agent is limited until the reset time. While it is limited:

- `$sb_limit` shows `limited→15:00`;
- a toast gives the reset time;
- nudges and stall pings to it pause, and its mail stays unread;
- your own chat is still typed in, as in the original app.

A short-lived `sb limits wake` (one per office, under a flock) sleeps
until the reset. It then checks the pane again. If the notice is gone,
the limit is lifted, a toast says nudges resume, and a router pass
delivers what waited. If the notice is still there, it waits again. An
agent seen working again, or a prompt it accepts, is no longer limited.

**Switching accounts.** A limit belongs to the account that hit it. sb
notes which account each provider is logged in as, without reading any
secret: Claude's `oauthAccount.accountUuid` in `.claude.json` (only a hash
is kept; `.credentials.json` is never opened), and the file identity
(inode, size, time) of Codex's `auth.json` and Gemini's
`google_accounts.json`, never their contents. After `/login` with another
Claude account, the old account's limits are lifted (a toast, `limit-cleared`
in the log), the old notice still on screen no longer counts, the usage
windows show "—" until the new account reports, and a router pass delivers
the mail that waited. A Codex `auth.json` also changes on a token refresh,
so there the panes are only checked again: an agent whose notice is still
on screen is held again. When sb cannot tell (an API key, a Codex account
switch with the notice still showing), say it yourself:
`sb limits clear [agent|--provider claude|codex|gemini|--all]`, the
`Office: clear usage limits` action, or `l` (this agent) / `L` (all, and
the windows) in Cost / Limits. The breaker is untouched.

**Usage windows (5-hour and weekly).** On a Claude Pro/Max or ChatGPT plan
the dollar cost says little: the plan's windows are the limit. The top of
Cost / Limits shows, per provider, how much of the 5-hour window and of the
week is used, with a bar, the percentage and "resets in 2h 05m". Claude's
per-model weekly caps (Opus, Sonnet) show when the plan has them. Each
provider says when it was last seen. A bar turns amber at 80% and red at
95%. The header shows `5h 42% · wk 61%` when there is room. A herdr toast
says so the first time a window passes 80% and again at 95% (once per level
per window; a window that resets starts over). The router looks at most
once a minute. Change the levels in Setup → office settings, *Usage alerts
at* (`70,90`, or `off`), saved as `usage_alerts` in `office.json`. No
credentials are read:

- Claude: each Claude agent's own `settings.json` sets its status line to
  `sb statusline`. Claude Code passes it the plan's `rate_limits`; sb saves
  the latest office-wide in `hive/.cost/ratelimits.json` and prints
  `model · 5h 42% · week 61%` as the agent's status line. Your own
  `statusLine` in `~/.claude/settings.json` is untouched: only the agents'
  settings get sb's.
- Codex: the newest `token_count` event in the agents' rollouts
  (`agents/<name>/.codex/sessions`) carries its primary and secondary
  windows.
- Gemini CLI and the other engines expose no plan window without an API
  call, so they are not shown.

An API-key account has no windows: the block then says none was seen yet.
