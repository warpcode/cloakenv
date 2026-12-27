# CLI Command Reference

`cloakenv` exposes a focused, zero-leak CLI surface. No command or flag can print raw secret values to `stdout`.

---

## Global Flags

Global flags are parsed anywhere before `--` (conventionally **before** the subcommand):

```bash
cloakenv [-c <config_path>] [-h|--help] [-v|--version] <subcommand> [args]
```

| Flag | Description |
|---|---|
| `-c <config_path>` | Load an alternate YAML configuration file (default: `~/.config/cloakenv/config.yaml`). |
| `-h`, `--help` | Display help information. |
| `-v`, `--version` | Print build and runtime version information. |

---

## `run` — Execute Commands with Autoloaded Secrets

Wraps a child command with declarative `envs:`, `templates:`, ephemeral `0600` file delivery, and real-time `stdout`/`stderr` masking. When no masking secrets (length ≥ 4), cleanup hooks, or custom stdio writers apply, `run` uses direct `syscall.Exec` on Unix (replacing the process); otherwise it supervises the child process, forwarding the first `SIGINT`/`SIGTERM` and terminating on a second signal while guaranteeing cleanup.

```bash
cloakenv [-c config_path] run [-E] [--no-autoload] [--dry-run] -- <command> [args]
```

### Flags
| Flag | Description |
|---|---|
| `-E` | Start with an empty environment (do not inherit parent process environment variables). |
| `--no-autoload` | Disable `autoload:` rule matching for this invocation. |
| `--dry-run` | Preview the command, injected variable names, template delivery modes, and any warnings (with secrets masked) without executing. |

### Examples
```bash
# Execute with autoloaded envs, ephemeral files, and output masking
cloakenv run -- python app.py

# Start with a clean environment (-E)
cloakenv run -E -- ./scripts/deploy.sh prod

# Preview without running
cloakenv run --dry-run -- python app.py
```

---

## `inspect` — Preview Resolved Envs & Templates (`<REDACTED>`)

Evaluates queries, `RuleEngine` transforms, template drivers, dynamic references, and `autoload:` matches without executing commands. **Every secret value is unconditionally replaced with `<REDACTED>`** (and `exec` returns `<REDACTED:exec>` with a warning).

```bash
cloakenv [-c config_path] inspect [-o text|json|yaml]
cloakenv [-c config_path] inspect env <name> [-o text|json|yaml]
cloakenv [-c config_path] inspect template <name> [-o text|json|yaml]
cloakenv [-c config_path] inspect [-o text|json|yaml] run -- <command> [args]
```

*(If `<name>` is unambiguous across `envs:` and `templates:`, `cloakenv inspect <name>` resolves it automatically. `inspect command` is accepted as an alias for `inspect run`, and `inspect -- <command> [args]` invokes command inspection directly.)*

### Flags
| Flag | Description |
|---|---|
| `-o`, `--output <format>` | Output format: `text` (default), `json`, or `yaml`. |

Reports include matched entry metadata (`via=` attribution for dynamically resolved entries), `Resolution trace:` steps when dynamic references are evaluated, `content_bytes` for `inspect template`, and any preview `Warnings:`.

### Example Output
```bash
$ cloakenv inspect env app_env
Env: app_env
Matched entries (1):
  - [work] OpenAI tags=[ai] keys=[API_KEY]
Generated variables:
  API_KEY=<REDACTED>
```

---

## `auth` — Manage Vault Authentication

Stores, verifies, or removes KeePass vault unlock credentials in the OS keyring (`provider/<vault>`).

```bash
cloakenv [-c config_path] auth login <vault>
cloakenv [-c config_path] auth forget <vault>
cloakenv [-c config_path] auth status [vault] [-o text|json|yaml]
```

### Subcommands
- `login <vault>`: Prompts securely (or reads a line from stdin) to store unlock credentials in the OS keyring and validates vault access. Currently supported for `provider: keepass` vaults only.
- `forget <vault>`: Removes stored unlock credentials for `<vault>` from the OS keyring. Currently supported for `provider: keepass` vaults only.
- `status [vault]`: Checks vault unlock and connection readiness for one vault or all configured vaults (`ACTIVE` / `ERROR`, with `vault_path` and `latency` in `json`/`yaml` output).

---

## `cache` — Local Encrypted Cache Management

Manages entries stored by per-vault [transparent caching](../providers/caching.md) and the standalone cache directory (`<UserCacheDir>/<prefix>`).

```bash
cloakenv [-c config_path] cache clear
cloakenv [-c config_path] cache prune
```

- `clear`: Deletes all cached entries from the standalone cache directory and across configured vaults with caching enabled (`keyring.DeleteAll` on `<prefix>_vault_cache` for `keyring` mode; zero-overwrite and unlink for `encrypted_disk` mode).
- `prune`: Removes expired cache entries from the standalone cache directory and `encrypted_disk` per-vault caches (also removing malformed/un-decryptable vault cache files). OS keyring mode cannot be enumerated, so expired `keyring` cache entries are shredded on read.

---

## `doctor` — Diagnose Environment & Config

Validates `config.yaml` syntax and schema (including non-boolean checks for `exec.{enabled,inherit_env,mask_output}` and `templating.dynamic_refs.enabled` even without `--strict`), unsupported key rejections, template syntax, autoload regexes, `exec:` allowlist policy (resolving paths without executing), `templating.dynamic_refs` policy, the static reference graph (warning on static cycles and noting dynamic-name references as runtime-checked), cache directory permissions (`0700`), provider dependencies (`gpg`, `.kdbx` / key file accessibility), and stale ephemeral files.

```bash
cloakenv [-c config_path] doctor [--strict]
```

### Flags
| Flag | Description |
|---|---|
| `--strict` | Reject unknown YAML fields (`KnownFields(true)` + strict template/vault-source/rule/cache key checks) and exit non-zero on warnings. |

---

## `completion` — Generate Shell Autocompletion Scripts

Outputs autocompletion scripts for supported shells (`pwsh` is accepted as an alias for `powershell`):

```bash
cloakenv completion <bash|zsh|fish|powershell>
```

---

## `version` — Print Build & Runtime Version

Prints build metadata (version, commit, build date, Go runtime, and platform; falls back to embedded Go VCS build info when unset):

```bash
cloakenv version
```

---

## `internal` — Developer & Shell Hook Helpers

```bash
cloakenv [-c config_path] internal match-alias [--json] -- <command> [args]
cloakenv [-c config_path] internal list-vaults
```

- `match-alias`: Exits `0` if `<command>` matches an `autoload:` rule (printing the matched pattern, or full match metadata with `--json`), and exits `1` otherwise (emitting a stderr warning if command substitution fails). Designed for [shell auto-wrapping hooks](../guides/shell-integration.md).
- `list-vaults`: Prints configured vault names sorted alphabetically (used by shell completions).
