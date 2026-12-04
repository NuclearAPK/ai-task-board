# Contributing

Thanks for your interest in `ai-task-board`.

## Workflow

1. Open an issue first for anything larger than a small fix.
2. Behaviour changes start with a spec in `specs/` (requirements and
   Given/When/Then acceptance criteria), then a plan, then code.
3. Fork, create a branch from `main`, keep commits focused.
4. Open a pull request using the template and link the issue.

## Development

Requirements: Go 1.26+.

```sh
go build ./...
go vet ./...
go test ./...
golangci-lint run
```

- Pure Go only: no CGO (SQLite uses `modernc.org/sqlite`).
- Layers: `api`, `mcpserver` and `web` call `service`; `service` uses `store`
  and `jira` through interfaces; `domain` has no dependencies.
- Add or update tests with every change.
- Update `CHANGELOG.md` under `Unreleased`.

## Commit messages

Use [Conventional Commits](https://www.conventionalcommits.org/):
`feat:`, `fix:`, `docs:`, `test:`, `refactor:`, `chore:`, `ci:`.

## Runner smoke test

This section was added by the runner smoke test.
