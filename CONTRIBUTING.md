# Contributing

scranton-branch-herdr is open source (Apache 2.0) and pull requests are
welcome: bug fixes, new connectors and engines, docs, tests. A good pull
request is one a maintainer can review without guessing: it says **why**,
explains **what** it changes, and meets the **quality bar** below.

## Before you start

- **Bugs**: open an issue with what you ran, what you expected, what
  happened, and `sb doctor` output (remove anything private). A pull request
  that fixes it can come with it or after it.
- **Features and larger changes**: open an issue first and describe the
  problem you want solved. It saves you work on something that does not fit.
- **Security issues** (a way out of the sandbox, past the tool guard, to a
  key, or around an approval or a policy): do not open a public issue. Use
  GitHub's *Report a vulnerability* (Security tab) so it can be fixed before
  it is public.

## What a pull request must have

1. **A reason.** The problem it solves or the need behind it, in your own
   words. Link the issue if there is one.
2. **An explanation.** What changes, how, and why this way rather than
   another. Call out anything a reviewer could miss: changed defaults,
   new permissions, new files written, migrations, compatibility.
3. **How you tested it.** The commands you ran and what you checked by hand
   (engine, OS, herdr version).
4. **One concern.** A fix, a feature or a refactor, not all three. No
   unrelated formatting or renames.

The pull request template asks for these. A pull request without a reason
or an explanation may be closed with a note asking for them.

## Quality bar

CI runs these on every pull request and must be green:

```sh
gofmt -l cmd internal          # must print nothing
go vet ./...
go test ./...
GOOS=darwin GOARCH=arm64 go build -o /dev/null ./cmd/sb   # still builds for macOS
```

On top of that:

- **Tests for behaviour.** A bug fix comes with a test that fails without
  it; a feature with tests of what it does and what it refuses. Tests use
  temp dirs and never touch the real HOME, herdr session or network.
- **Fail closed.** Anything on the security path (sandbox profiles, the tool
  guard, the gateways and relays, approvals, the policy) refuses when it
  cannot decide or cannot be set up. Explain the threat you considered and
  test the refusal, not only the happy path. Never widen what an agent can
  see or reach by default.
- **Keys stay outside.** No secret in argv, logs, the hive, an agent's
  environment or its prompt. Masking and redaction tests stay green.
- **Small and plain.** Standard library first; a new dependency needs a
  reason in the pull request (the binary is static and pure Go, CGO off).
  Follow the code around you: names, error messages that say what to do
  next, comments that say why.
- **Docs with behaviour.** A change users can see updates the page under
  [docs/](docs/README.md) that describes it, and `sb <command> -h` if
  flags change.
- **Commits.** Clear messages: a short summary line, then what and why.
  Keep history readable; squash fixups before review.

macOS is beta: it must build, and its tests run in CI on a Mac without
failing the workflow yet. Paths there go through links (`/var` is
`/private/var`), there is no `/proc`, and `true` is in `/usr/bin`.

## Development

You need Go 1.26 or later, and on Linux bubblewrap for the sandboxed
end-to-end suites.

```sh
./scripts/build.sh                # bin/sb (does not touch ~/.local/bin/sb)
go test ./...                     # unit tests (guard tests ported from Scranton Branch)
scripts/sbtest.sh up              # isolated herdr server: HOME=/tmp/sbhome, session sbtest
scripts/e2e.sh                    # end to end against it, with a fake claude herdr recognises
scripts/e2e-bwrap.sh              # a fake Codex inside the real bubblewrap: tools, connectors, escapes, own server
scripts/e2e-cost.sh               # cost, breaker and usage limits, own server (HOME=/tmp/sbhome-cost)
scripts/e2e-automation.sh         # temps, schedules, pause, task changes: a session and a HOME of its own
scripts/sbtest.sh down
```

The test server uses its own HOME, so linking the plugin there never
touches your own herdr. Run the end-to-end suites that cover what you
changed and say so in the pull request.

Where things are: [Architecture](docs/architecture.md) for the pieces,
[Security model](docs/security.md) for what must not break.

## License

By contributing you agree that your contribution is licensed under the
[Apache License 2.0](LICENSE), as the rest of the project.

## Trying a build next to the installed one

A build of a branch can run beside the `sb` you use, with its own offices:

```sh
go build -o /tmp/sb-try/sb ./cmd/sb
export SB_HOME=/tmp/sb-try/state SB_BIN=/tmp/sb-try/sb
$SB_BIN office new try --project /tmp/sb-try/project
```

Without `SB_BIN` the agents' hooks run `~/.local/bin/sb`, the installed one.
The panes and tabs that herdr opens for the plugin (popups, the dashboard tab,
a file in a tab or a split) run the installed plugin's `sb` too: to try those,
run the command in a pane (`$SB_BIN manage`, `$SB_BIN view FILE`).
