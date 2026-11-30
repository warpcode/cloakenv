# Contributing to cloakenv

Thank you for contributing to `cloakenv`! We welcome bug reports, feature requests, documentation improvements, and code contributions.

---

## 🛠️ Development Setup & Workflow

### Prerequisites
- Go 1.26.6+ (or version matching `go.mod`)
- Git
- `make`

### Dev Container
This repository includes a `.devcontainer/` configuration with Go 1.26, `golangci-lint`, `govulncheck`, `jq`, `shellcheck`, and the GitHub CLI preinstalled. Open the repository in VS Code (or any Dev Container-compatible IDE) and select **Reopen in Container** to start developing with the full toolchain and editor extensions configured automatically.

### Building and Testing

```bash
make build            # Compiles binary to bin/cloakenv
make run              # Runs cloakenv via go run .
make test             # Runs tests with race detector (go test -v -race ./...)
make bench            # Runs performance benchmarks across all packages
make fmt              # Formats Go code (go fmt ./...)
make vet              # Runs go vet analysis
make lint             # Runs golangci-lint static analysis (golangci-lint run)
make verify           # Complete pipeline: build, vet, format check, race tests
```

### Linting
CI runs full static analysis using `golangci-lint`:
```bash
make lint
# or directly via go run:
go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0 run
```

On same-repository pull requests, CI publishes lint findings and Go test
failures as an automated review with inline comments from `github-actions[bot]`.
Lint findings link to their source file and line, anchoring inline comments to
changed lines in the pull request diff; test failures include failure output and
test names. Status checks continue to fail independently of review publication.
Fork pull requests run lint and tests in an isolated, read-only context, but do
not receive automated reviews because their workflow token cannot write pull
request reviews.

The lint job produces a SARIF 2.1.0 report. Failed Go test jobs also convert
their file/line diagnostics and failed test names to SARIF; the review job
combines all available reports with `sarif-to-comment.sh` into one GitHub review
request. The script skips posting when reports contain no findings, or surfaces
errors if checks failed without diagnostics.

The CI workflow runs on `pull_request` with least-privilege `contents: read`
permissions for code execution in the lint and test jobs. The review job is
the only job granted `pull-requests: write`, and only executes on
same-repository pull requests. To use these reviews as a merge gate, enable
pull request reviews in repository rulesets or branch protection and keep the
lint status check required. Automated change requests do not replace required
human approvals.

---

## 🔀 Git Workflow & Branching

- **Default Branch**: `main`. All pull requests must be based on and target `origin/main`.
- **Pull Strategy**: Rebase on pull (`git pull --rebase`). Avoid merge commits in feature branches.
- **Merge Strategy**: Pull requests are squash-merged into `main` to preserve a clean, linear history.
- **Branch Cleanup**: Delete feature branches immediately after merging.

---

## 📝 Commit Conventions

All commit messages must follow the [Conventional Commits](https://www.conventionalcommits.org/) specification:

```
<type>(<scope>): <short description>
```

### Common Types:
- `feat`: A new user-facing feature or provider backend.
- `fix`: A bug fix.
- `docs`: Documentation updates or additions.
- `test`: Adding or refactoring unit/integration tests or benchmarks.
- `refactor`: Code changes that neither fix a bug nor add a feature.
- `perf`: Performance improvements.
- `ci`: CI/CD workflow and automation updates.
- `build`: Build system, Makefile, or dependency updates.
- `chore`: Maintenance tasks or tooling adjustments.

### Examples:
```
feat(provider): add 1Password read-only provider backend
fix(engine): handle missing template key in rule evaluation
test(engine): add benchmark for concurrent RuleEngine execution
docs: update pipeline and config schema guides for new rule option
```

---

## 📚 Documentation & Consistency Audit

Whenever a Pull Request **adds, modifies, or removes** any feature, provider, CLI flag/subcommand, configuration option, rule behavior, or template function, you MUST audit the documentation in the same PR to keep it accurate and synchronized with the code:

1. **User & Operator Guides (`docs/`)**: Update affected pages across `docs/getting-started/`, `docs/providers/`, `docs/pipeline/`, `docs/execution/`, `docs/cli/`, `docs/security/`, `docs/guides/`, and `docs/reference/` (including [`docs/README.md`](docs/README.md) if new pages are added).
2. **Overview & Examples**: Update [`README.md`](README.md) and [`examples/config.yaml`](examples/config.yaml) when user-facing features, CLI commands, `Makefile` targets, or configuration schemas change.
3. **Architecture & Agent Contracts**: Update [`AGENTS.md`](AGENTS.md) and relevant records in `docs/adr/` or `docs/plans/` if package boundaries, security invariants, or architectural decisions change.
4. **Terminology Consistency**: Do not describe unreleased or removed behaviour as a prior-product compatibility layer; use "removed", "unsupported", or "not provided" (enforced by `scripts/check-terminology.sh` via `make agents-check`).

---

## 🚀 Pull Request Checklist

Before opening or requesting review on a Pull Request:
1. **Pass Verification**: Run `make verify` and `make agents-check` locally. All compilation, formatting, documentation contract checks, and race-detected tests must pass.
2. **Documentation Audit**: Verify that `docs/`, `README.md`, `examples/config.yaml`, and `AGENTS.md` accurately reflect any added, modified, or removed features.
3. **Clean Scope**: Keep pull requests focused and surgical. Avoid combining unrelated refactors or formatting churn with feature additions.
4. **No Unapproved Dependencies**: Do not introduce new dependencies in `go.mod` without prior discussion and approval.
5. **Cross-Platform Compatibility**: Ensure code compiles and passes tests on Linux, macOS, and Windows. OS-specific code must be gated with Go build tags.
6. **No Secret Leakage**: Never commit live secrets or output sensitive data in logs, error strings, or tests.
7. **PR Fields**: Include a clear title (Conventional Commits), a concise summary of changes, motivation/rationale, and verification steps.
