## Why

<!-- The problem this solves or the need behind it. Link the issue: Fixes #123 -->

## What changes

<!-- What it does and how, and why this way. Call out changed defaults,
new permissions or access, files written, compatibility. -->

## How it was tested

<!-- Commands run, e2e suites, manual checks (engine, OS, herdr version). -->

## Checklist

- [ ] `gofmt -l cmd internal` prints nothing, `go vet ./...` and `go test ./...` pass
- [ ] Tests cover the change (a bug fix has a test that fails without it)
- [ ] Security path (sandbox, guard, gateways, approvals, policy): fails closed, refusal tested, nothing widened by default; or not touched
- [ ] No secrets in argv, logs, the hive, an agent's environment or prompt
- [ ] Docs under `docs/` updated for anything users can see
- [ ] One concern, no unrelated changes
