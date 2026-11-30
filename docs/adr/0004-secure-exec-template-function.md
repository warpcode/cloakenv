# ADR-0004: Secure Allowlisted `exec` Template Function and Per-Resolution `TemplateSession`

| Metadata | Details |
|---|---|
| **Status** | Accepted |
| **Date** | 2026-11-29 |
| **Deciders** | warpcode |
| **Updates** | [ADR-0003](0003-declarative-envs-templates-and-zero-leak-cli.md) (adds opt-in allowlisted `exec` and `list` template helpers) |
| **Reversibility** | Two-way |

---

## 1. Context and Problem Statement

Several developer and cloud credentials (for example `gh auth token`, `op read op://...`, `aws sts get-session-token`, and `gcloud auth print-access-token`) are produced dynamically by external CLI tools rather than stored statically in KeePass, `pass`, or HashiCorp Vault.

Executing external commands via an unrestricted shell (`sh -c`, `bash -c`, `cmd /c`) inside templates introduces severe risks:
1. **Shell injection**: Interpolated secrets or entry attributes containing `;`, `|`, `&`, `$(...)`, backticks, quotes, or newlines can execute arbitrary commands.
2. **Unbounded side effects in preview paths**: `cloakenv inspect`, `cloakenv run --dry-run`, `cloakenv doctor`, and `config.Validate` must never invoke external tools.
3. **Environment & credential leakage**: Passing `cloakenv`'s full process environment or internal keyring/cache tokens to external helpers violates least privilege.
4. **Secret exfiltration**: Command arguments, stderr, or stdout could leak into error messages, audit logs, or unmasked child process output.

---

## 2. Decision Drivers

- **P0 (Command & Template Injection Prevention)**: Never invoke a shell; resolve executables strictly via `exec.LookPath` against an explicit `exec.allow` list; reject `exec.ErrDot` and relative paths; never re-evaluate stdout as a Go template.
- **P0 (Zero Side Effects in Preview & Validation)**: `config.Validate`, `doctor`, `inspect`, and `run --dry-run` never execute external commands.
- **P1 (Bounded Execution & Isolation)**: Enforce timeouts with process-group termination, stdout byte caps, isolated child environments by default, and sanitized errors with no args, stdout, or stderr.
- **P1 (Auditability & Masking)**: Audit executions as `exec://<basename>` (`SUCCESS`/`ERROR`/`DENIED`) and register stdout in `MaskSecrets` by default (`mask_output: true`).

---

## 3. Decision Outcome

### 3.1 Per-Resolution `TemplateSession`
Introduce `TemplateSession` carrying `ctx`, immutable `*ExecRunner`, `preview bool`, `*audit.Logger`, singleflight memoization map (`memo`), `SecretCollector`, and preview `warnings`. Thread `TemplateSession` through `RuleEngine.ApplyWithTraceWithSession`, `EnvsBuilder.BuildDetailedWithSession`, `TemplatesRenderer.RenderDetailedWithSession`, and `EnvBuilder.BuildEnvForCommandDetails` without storing request state on shared structs or package globals. `EvaluateQueryPredicate` remains completely pure and never receives an exec runner.

### 3.2 Opt-In `exec:` Policy Schema
`exec:` is opt-in and disabled by default (`enabled: false`):
- `enabled` (`bool`, default `false`): must be a YAML boolean; fails closed if used while disabled.
- `timeout` (`duration`, default `5s`, max `60s`): bounds command execution via `context.WithTimeout` and kills the entire process tree (`Setpgid` + negative-PID `SIGKILL` on Unix; `CREATE_NEW_PROCESS_GROUP` + `taskkill /T /F` on Windows) plus `WaitDelay`.
- `max_output_bytes` (`int`, default `1048576` / 1 MiB, max `16777216` / 16 MiB): enforced with a limited writer that cancels and kills the process group when exceeded.
- `inherit_env` (`bool`, default `false`): when `false`, child processes receive only `PATH`, `HOME`, and `exec.env`. When `true`, parent variables are inherited except `CLOAKENV_*` and internal cache/keyring token variables (`CACHE_TOKEN`, `CACHE_DISK_TOKEN`, `CACHE_MASTER_KEY`, `KEYRING_TOKEN`, `KEYRING_PASSWORD`, `KEYRING_PASS`).
- `cwd` (`string`): optional working directory supporting `~` expansion and config-relative anchoring.
- `allow` (`[]string`): mandatory non-empty list when `enabled: true`; entries must be bare names or absolute paths with no globs, NULs, newlines, or relative path separators.
- `allow_args` (`map[string][][]string`): optional per-command argv prefix allowlist for `argv[1:]`.
- `mask_output` (`*bool`, default `true`): registers trimmed stdout in `SecretCollector` so it is masked by `MaskTrie` during `cloakenv run`.

### 3.3 Call Forms, Allowed Contexts, and Preview Semantics
- `exec` accepts variadic arguments (`{{ exec "gh" "auth" "token" }}`), a `list` call (`{{ exec (list "gh" "auth" "token") }}`), or a single slice/array (`{{ exec .argv }}`). Non-string scalar arguments convert via `fmt.Sprint`; `nil`, NUL bytes, and unsupported composite types are rejected.
- Trailing `\r\n` and `\n` are trimmed from stdout while preserving internal and leading whitespace; stdout is never re-parsed as a template.
- **Allowed contexts**: `templates:` (`driver: template` inline `template:` and `path:` files), `rules:` `type: set` values, `autoload` inline env values, and `autoload` templated `path:` values.
- **Rejected contexts**: `query:` predicates, `pass` rules, `match` keys/values, and `set` keys. AST inspection rejects `exec` in disallowed contexts even inside untaken conditional branches.
- **Preview mode (`inspect`, `run --dry-run`)**: Validates policy and returns deterministic `<REDACTED:exec>` while recording a session warning, without calling external commands. Downstream structured parsers (`fromJSON`, `fromYAML`) report a clear preview error when encountering `<REDACTED:exec>`.

### 3.4 Threat Model Notes & Trade-Offs
- **TOCTOU limitations**: Resolving `exec.LookPath` + `filepath.EvalSymlinks` before `exec.CommandContext` assumes allowlisted binary directories are root/operator-controlled and not writable by untrusted local users between lookup and exec.
- **Over-masking trade-off (`mask_output: true`)**: Registering the full trimmed `exec` stdout string in `MaskSecrets` ensures the whole stdout payload is masked (and extracted sub-values from JSON/YAML are masked when emitted as resolved env or template values), at the cost of potentially masking benign substrings if an external command returns common words; operators can set `mask_output: false` if needed.
- **Per-session memoization**: Identical `(resolvedPath, args...)` calls within a single resolution session share one concurrent execution via singleflight; cross-run encrypted TTL caching is deferred to a separate change.

---

## 4. Consequences

- External CLI credential helpers can be integrated safely without shell injection, stdin hangs, or plaintext leaks in `inspect`/`run --dry-run`/audit logs.
- `RuleEngine`, `EnvsBuilder`, `TemplatesRenderer`, and `EnvBuilder` share a clean per-resolution `TemplateSession` foundation for future session-scoped helpers.
