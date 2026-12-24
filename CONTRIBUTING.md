# Contributing to TugDB

TugDB handles the most valuable part of an application: its data. The rules below exist so that a mistake gets caught in review or by a test, not in someone's production database.

## Branches

| Branch | Purpose |
|---|---|
| `main` | Released code only. |
| `develop` | Integration branch and the base for all work. GitHub's default branch. |
| `<type>/<topic>` | One branch per change, created from `develop`. |

Types: `feat/` (new capability), `fix/` (bug fix), `docs/`, `test/` (tests or lab), `chore/` (tooling, dependencies), `spike/` (research).

## Workflow

```bash
git fetch origin
git switch -c feat/runner-ssh-exec origin/develop

# … make the change, with tests …

make vet test                 # must pass
make test-integration         # when touching database code (needs make dev-db)
make lab-demo                 # when touching inspect/plan or the lab (needs make lab-up)

git push -u origin feat/runner-ssh-exec
gh pr create --base develop
```

- Never commit directly to `develop` or `main`.
- Keep a pull request to one change. Split unrelated work into separate PRs.
- Merging into `develop` happens after review. `develop` is merged into `main` for a release.

## Continuous integration

GitHub Actions ([`.github/workflows/ci.yml`](.github/workflows/ci.yml)) runs on every pull request and on pushes to `develop` and `main`:

| Job | Checks |
|---|---|
| Unit tests (Ubuntu and macOS) | `gofmt`, `go vet`, `go test -race ./...` |
| Builds and scripts | Builds for every release platform plus Windows; the integration tests compile; ShellCheck on `scripts/` and `lab.sh`; `scripts/release.sh` end to end with a throwaway version; the install script installs that build |

A pull request is merged only with CI green. CI doesn't run the integration tests or the lab: they need Docker databases and an SSH host, so they still run locally before every pull request, as above, and the pull request says which ones ran.

The workflow pins each action to a full commit hash (with the version in a comment). To update an action, take the new release's commit from its repository.

## Commits

- First line: imperative and under ~70 characters ("Add hidden-routine check to plan"). Blank line, then the why.
- No attribution trailers (`Co-Authored-By`, "Generated with …").
- Never commit secrets. `tests/lab/.secrets/`, `.env` and `*.db` are git-ignored; check `git status` before committing.

## Pull requests

A PR description says:
1. **What** changes, and **why**.
2. **Which failure** in the [failure catalogue](docs/decisions/0001-beat-the-script.md) it addresses, if any.
3. **How it was tested**: commands run and their results, including what was *not* tested.

## Engineering rules

From the spec (§39) and the decision records:

1. Every check in `tug plan` gets a unit test in `internal/planner`, both firing and not firing.
2. Database code gets an integration test against both MySQL and MariaDB.
3. A new way migrations fail goes into the failure catalogue first, then gets built.
4. Tests must not hide failures: skip only when a server is unreachable, never on other errors.
5. Correctness is judged by the independent oracle, never only by TugDB's own verification.
6. Never log or print credentials. Never accept passwords as flag values.
7. Never perform a destructive operation without explicit confirmation.
8. Say plainly when TugDB falls back to something slower or less safe.
9. Decisions that change direction get a decision record in `docs/decisions/` (next number, status, context, decision, consequences).
10. Documentation is updated in the same PR as the behaviour it describes.

## Layout

```
cmd/tug/                  entry point
internal/app/             product name, binary name, version
internal/cli/             commands (thin: parse → call → render)
internal/config/          local paths
internal/connection/      connection model, validation, SSH tunnel
internal/secrets/         OS credential store + environment override
internal/database/        engine-neutral inventory types
internal/database/mysql/  MySQL + MariaDB adapter
internal/engines/         external tool detection
internal/planner/         assessment rules (pure, no I/O)
internal/migrate/         controller: where the runner goes, deploying and following it
internal/remote/          SSH commands and uploads
internal/runner/          the server side: stages, MyDumper/MyLoader, resume
internal/throttle/        source load and when to pause
internal/verify/          row checksums and object comparison
internal/state/sqlite/    state database and schema migrations
tests/lab/                Docker test lab, seed generator, oracle, demo
docs/                     guides, reference, decisions, spikes
```

## License

TugDB is licensed under the [Apache License, Version 2.0](LICENSE). Contributions are accepted under the same license (section 5 of the license).
