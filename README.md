# cloakenv

[![Go Report Card](https://goreportcard.com/badge/github.com/warpcode/cloakenv)](https://goreportcard.com/report/github.com/warpcode/cloakenv)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

**Pluggable secret orchestrator and declarative runtime environment injector.**

`cloakenv` eliminates plaintext secret sprawl. Instead of writing credentials to unencrypted `.env` files or exposing secrets via raw CLI getters, `cloakenv` reads entries from pure read-only backends (KeePass, `pass`, HashiCorp Vault, OS Keyring, process environment, and encrypted cache), transforms them declaratively through `envs:` and `templates:` pipelines, masks secrets in child process output, and delivers them strictly for child command execution.

---

## Table of Contents

- [Documentation Hub (`docs/`)](#documentation-hub-docs)
- [Why cloakenv?](#why-cloakenv)
- [How It Works](#how-it-works)
- [Prerequisites](#prerequisites)
- [Installation](#installation)
- [Quick Start](#quick-start)
- [Core Concepts](#core-concepts)
  - [Read-Only Vaults & Flat `Entry` Model](#read-only-vaults--flat-entry-model)
  - [Declarative `envs:` & `RuleEngine` (`pass`, `match`, `set`)](#declarative-envs--ruleengine-pass-match-set)
  - [Declarative `templates:` & Delivery](#declarative-templates--delivery)
- [CLI Command Reference](#cli-command-reference)
  - [`run` — Execute Commands with Autoloaded Secrets](#run--execute-commands-with-autoloaded-secrets)
  - [`inspect` — Preview Resolved Envs & Templates (`<REDACTED>`)](#inspect--preview-resolved-envs--templates-redacted)
  - [`auth` — Manage Vault Authentication](#auth--manage-vault-authentication)
  - [`cache` — Local Encrypted Cache Management](#cache--local-encrypted-cache-management)
  - [`doctor` — Diagnose Environment & Config](#doctor--diagnose-environment--config)
  - [`completion` — Generate Shell Autocompletion Scripts](#completion--generate-shell-autocompletion-scripts)
  - [`version` — Print Build & Runtime Version](#version--print-build--runtime-version)
  - [`internal` — Developer & Hook Helpers](#internal--developer--hook-helpers)
- [Secret Providers](#secret-providers)
  - [KeePass (`keepass`)](#keepass-keepass)
  - [Password Store (`pass`)](#password-store-pass)
  - [HashiCorp Vault (`vault`)](#hashicorp-vault-vault)
  - [Process Environment (`env`)](#process-environment-env)
  - [OS Keyring (`keyring`)](#os-keyring-keyring)
  - [Transparent Per-Vault Caching (`cache`)](#transparent-per-vault-caching-cache)
- [Pure Go Template Functions Reference](#pure-go-template-functions-reference)
- [External command execution (`exec`)](#external-command-execution-exec)
- [Dynamic template references](#dynamic-template-references)
- [Command Autoloading & Ephemeral File Delivery](#command-autoloading--ephemeral-file-delivery)
- [Configuration Reference (`config.yaml`)](#configuration-reference-configyaml)
- [Headless & CI/CD Usage](#headless--cicd-usage)
- [Development & Testing](#development--testing)
- [License](#license)

---

## Documentation Hub (`docs/`)

For full guides, provider deep-dives, rule engine examples, cookbooks, and configuration references, visit the **[Documentation Portal](docs/README.md)**:

| Section | Highlights |
|---|---|
| **[Getting Started](docs/getting-started/quickstart.md)** | [Installation & Cosign/SLSA Verification](docs/getting-started/installation.md), [Quick Start](docs/getting-started/quickstart.md), [Core Concepts](docs/getting-started/core-concepts.md) |
| **[Secret Providers](docs/providers/README.md)** | [KeePass](docs/providers/keepass.md), [Pass](docs/providers/pass.md), [HashiCorp Vault](docs/providers/vault.md), [Env](docs/providers/env.md), [OS Keyring](docs/providers/keyring.md), [Caching](docs/providers/caching.md) |
| **[Transformation Pipeline](docs/pipeline/README.md)** | [Queries](docs/pipeline/queries.md), [Rules (`pass`/`match`/`set`)](docs/pipeline/rules.md), [Envs](docs/pipeline/envs.md), [Templates](docs/pipeline/templates.md), [Template Functions](docs/pipeline/template-functions.md) |
| **[Execution & Delivery](docs/execution/autoload.md)** | [Autoloading](docs/execution/autoload.md), [Ephemeral Delivery](docs/execution/template-delivery.md), [Stream Masking](docs/execution/stream-masking.md) |
| **[CLI & Security](docs/cli/README.md)** | [CLI Reference](docs/cli/README.md), [Threat Model](docs/security/threat-model.md), [Audit Logging](docs/security/audit-logging.md) |
| **[Usage Guides](docs/guides/ai-agents-and-litellm.md)** | [AI Agents & LiteLLM](docs/guides/ai-agents-and-litellm.md), [Cloud & Kubernetes](docs/guides/cloud-and-kubernetes.md), [Shell Integration](docs/guides/shell-integration.md), [CI/CD](docs/guides/cicd-and-headless.md), [Troubleshooting](docs/guides/troubleshooting.md) |
| **[Reference](docs/reference/config-schema.md)** | [Config Schema](docs/reference/config-schema.md), [ADRs](docs/adr/README.md), [Plans](docs/plans/README.md) |

---

## Why cloakenv?

- **Zero-Leak CLI**: `cloakenv` never prints raw secrets to stdout—there are no `get`, `show`, `search`, `set`, `delete`, or `sync` commands. `cloakenv inspect` unconditionally emits `<REDACTED>` for every secret value.
- **Declarative Config Governance**: All filtering, key renaming, formatting, and templated file generation live inside `config.yaml` under `envs:`, `templates:`, and `autoload:`.
- **Stream Masking & Ephemeral Cleanup**: Child process stdout/stderr is scrubbed via an Aho-Corasick masking trie (`MaskingWriter`), and ephemeral template files prefer `/dev/shm` (`0700` dirs / `0600` files, `O_NOFOLLOW`) and are zero-filled and unlinked on exit.
- **Cross-Platform**: Supported on Linux, macOS, and Windows.

---

## How It Works

```mermaid
flowchart TD
    subgraph CLI ["1. Run or Inspect via CLI"]
        Cmd["cloakenv run -- python app.py"]
    end

    subgraph Pipeline ["2. Declarative Secret Pipeline"]
        Vaults["Read-Only Vaults (KeePass / pass / Vault / env / keyring)"]
        Rules["RuleEngine (pass / match / set)"]
        Templates["TemplatesRenderer (template / json / yaml / dotenv)"]
    end

    subgraph Runner ["3. Masked Child Execution"]
        Memory["Child Env + Ephemeral Temp Files (0600, zeroed on exit) + Stream Masker"]
    end

    Cmd --> Vaults
    Vaults --> Rules
    Rules --> Templates
    Rules --> Memory
    Templates --> Memory
```

---

## Prerequisites

- [Go](https://go.dev/) 1.26.6 or higher.
- A supported operating system credential store:
  - **macOS**: Keychain (built-in)
  - **Linux**: D-Bus Secret Service (`gnome-keyring`, `ksecretsservice`, or `keepassxc`)
  - **Windows**: Windows Credential Manager (built-in)

---

## Installation

### Using `go install` (Recommended)

```bash
go install github.com/warpcode/cloakenv@latest
```

### Direct Execution with `go run`

```bash
go run github.com/warpcode/cloakenv@latest --help
```

### Building from Source

```bash
git clone https://github.com/warpcode/cloakenv.git
cd cloakenv
make build
# Binary is compiled to bin/cloakenv
```

### Pre-compiled Binaries & Cryptographic Verification

Pre-compiled release archives (`.tar.gz` for Linux/macOS and `.zip` for Windows) are available on the [Releases](https://github.com/warpcode/cloakenv/releases) page.

Every release artifact includes a `checksums.txt` file, cryptographic keyless signature bundles (`.sigstore.json`) signed by Sigstore/Cosign via GitHub Actions OIDC, and verifiable SLSA Level 3 build provenance attestations.

#### 1. Verify `checksums.txt` with Cosign

```bash
# Keyless verification using the self-contained Sigstore bundle
cosign verify-blob \
  --bundle checksums.txt.sigstore.json \
  --certificate-identity-regexp "^https://github.com/warpcode/cloakenv/" \
  --certificate-oidc-issuer "https://token.actions.githubusercontent.com" \
  checksums.txt
```

#### 2. Verify Archive Checksum

```bash
sha256sum --ignore-missing -c checksums.txt
```

#### 3. Verify SLSA Level 3 Provenance with GitHub CLI

```bash
gh attestation verify cloakenv-linux-amd64.tar.gz --owner warpcode
```

---

## Quick Start

1. Declare your read-only vault, environment rule set, and command binding in `~/.config/cloakenv/config.yaml`:

```yaml
vaults:
  work:
    provider: keepass
    vault_path: ~/secrets/work.kdbx

envs:
  app_env:
    - vault: work
      query: '{{ eq .title "OpenAI" }}'
      rules:
        - type: pass
          include: ["API_KEY"]
          key_format: env

autoload:
  - match: "^python app\\.py$"
    envs:
      - app_env
```

2. Authenticate your KeePass database once in the OS keyring:

```bash
cloakenv auth login work
```

3. Safely audit resolved variable names and delivery targets without exposing secrets:

```bash
cloakenv inspect run -- python app.py
```

4. Run the command with in-memory secret injection and automatic stream masking:

```bash
cloakenv run -- python app.py
```

---

## Core Concepts

### Read-Only Vaults & Flat `Entry` Model

Every vault provider is strictly read-only and returns flat `Entry` maps containing raw secret attributes alongside canonical lowercase metadata keys:

- `title` — Entry title
- `path` — Canonical entry path within the vault
- `uuid` — Entry identifier (where supported)
- `tags` — List of tags (case-preserved; matched dynamically by `hasTag`)
- `group` — Group metadata map (`name`, `path`, `uuid`) when present

`env` and `keyring` are implicitly available by name without needing `vaults:` blocks, or can be explicitly declared to scope keys with `query:` (vault name `search` is reserved, `cache` cannot be shadowed, and `env`, `pass`, and `keyring` must match their provider).

### Declarative `envs:` & `RuleEngine` (`pass`, `match`, `set`)

Each named environment under `envs:` is an ordered list of vault sources (`vault`, optional pure Go `text/template` `query:` predicate, and ordered `rules:`).

- **`type: pass`**: Copies entry attributes matching optional `include` globs while excluding `exclude` globs (`exclude` overrides `include`), formatting keys with `key_format` (`none`, `env`, `snake`, `kebab`). Reserved metadata keys (`title`, `path`, `uuid`, `tags`, `group`, `vault`, `provider`) are never emitted by catch-all wildcards (`*`, `**`, or omitted `include`), though explicit `include:` entries still emit them.
- **`type: match`**: Matches attribute key regex (`match`) and/or serialized value regex (`value_match`), and renders target `key` and `value` using Go `text/template` (with `$1` / `${1}` capture expansions evaluated safely before template parsing).
- **`type: set`**: Evaluates a map of `values:` templates (`key: template`) with access to `.output` and entry fields, overwriting keys with last-rule-wins semantics.

### Declarative `templates:` & Delivery

Named templates under `templates:` produce structured payloads or hydrated files using four built-in drivers:

- **`template`** (default when `template:` or `path:` is set, or scalar shorthand): Executes a Go `text/template` with `.entries` (the list of rule-transformed entry maps).
- **`json`**: Serializes the resolved entries (`[]map[string]string` from `vaults:` rules) as JSON.
- **`yaml`**: Serializes the resolved entries (`[]map[string]string` from `vaults:` rules) as YAML.
- **`dotenv`**: Emits `KEY="VALUE"` lines from `vaults:` rules or `from_env:` with safe escaping (`$` and backticks escaped) and validates key names.

---

## CLI Command Reference

Global flags are accepted anywhere before `--` (conventionally before subcommands):
- `-c <config_path>` — Load an alternate configuration file (default: `~/.config/cloakenv/config.yaml`)
- `-h, --help` — Display help information
- `-v, --version` — Print version information

### `run` — Execute Commands with Autoloaded Secrets

```bash
cloakenv [-c config_path] run [-E] [--no-autoload] [--dry-run] -- <command> [args]
```

**Flags:**
- `-E` — Start with an empty environment (do not inherit parent process environment)
- `--no-autoload` — Disable command autoloading rules for this execution
- `--dry-run` — Preview resolved environment keys, templates (redacted), warnings, and command without executing

### `inspect` — Preview Resolved Envs & Templates (`<REDACTED>`)

```bash
cloakenv [-c config_path] inspect [-o text|json|yaml]
cloakenv [-c config_path] inspect env <name> [-o text|json|yaml]
cloakenv [-c config_path] inspect template <name> [-o text|json|yaml]
cloakenv [-c config_path] inspect [-o text|json|yaml] run -- <command> [args]
```

Evaluates queries, `RuleEngine` transforms, template drivers, and autoload matching to preview matched entry metadata, generated variable names, and delivery targets. All resolved secret values are unconditionally replaced with `<REDACTED>`.

**Flags:**
- `-o, --output <format>` — Output format: `text` (default), `json`, or `yaml`

### `auth` — Manage Vault Authentication

```bash
cloakenv [-c config_path] auth login <vault>
cloakenv [-c config_path] auth forget <vault>
cloakenv [-c config_path] auth status [vault] [-o text|json|yaml]
```

Prompts securely (or reads a line from stdin) to save KeePass vault unlock credentials in the OS keyring (`login`), remove stored KeePass credentials (`forget`), or check vault unlock and connection readiness for any configured vault (`status`).

### `cache` — Local Encrypted Cache Management

```bash
cloakenv [-c config_path] cache clear
cloakenv [-c config_path] cache prune
```

Clears all cached entries (standalone cache dir plus per-vault caches) or prunes expired cache records from the standalone cache and `encrypted_disk` per-vault caches (`keyring` mode entries are shredded on read).

### `doctor` — Diagnose Environment & Config

```bash
cloakenv [-c config_path] doctor [--strict]
```

Validates `config.yaml` schema, template syntax and function signatures, autoload regexes, `exec:` allowlist policy (non-executing), `templating.dynamic_refs` policy and static reference graph/cycles, cache directory permissions (`0700`), stale ephemeral files, and vault reachability (`--strict` enforces unknown-field rejection and treats warnings as errors).

### `completion` — Generate Shell Autocompletion Scripts

```bash
cloakenv completion <bash|zsh|fish|powershell>
```

### `version` — Print Build & Runtime Version

```bash
cloakenv version
```

### `internal` — Developer & Hook Helpers

```bash
cloakenv [-c config_path] internal match-alias [--json] -- <command> [args]
cloakenv [-c config_path] internal list-vaults
```

Used by shell integration hooks to inspect alias matches and configured vault names.

---

## Secret Providers

All providers implement pure read-only retrieval via `provider.SecretProvider` and `provider.SearchableProvider`:

### KeePass (`keepass`)

```yaml
vaults:
  work:
    provider: keepass
    vault_path: ~/secrets/work.kdbx
    key_file: ~/secrets/work.keyx        # optional key file
    key_file_env: WORK_KEEPASS_KEYFILE   # optional env var holding key file path
    resolve_references: false            # enable KeePass {REF:...} expansion
```

Exposes entry attributes (including `Password` and lowercase `password`), attachments, and canonical metadata (`title`, `path`, `uuid`, `tags`, `group`). Supports optional `query:` to prefilter KeePass group/entry paths.

### Password Store (`pass`)

```yaml
vaults:
  pass_store:
    provider: pass
    vault_path: ~/.password-store
    query: work/
```

Decrypts GPG-encrypted `.gpg` entries via `pass`/`gpg`, exposing the first line as `password`/`Password` and structured `Key: Value` lines as flat attributes. Supports optional `query:` to scope lookups to a subdirectory or entry prefix.

### HashiCorp Vault (`vault`)

```yaml
vaults:
  hcp_vault:
    provider: vault
    address: https://vault.example.com:8200
    mount_path: secret
    engine_version: 2       # 1 or 2 (default 2)
    namespace: admin        # optional Enterprise namespace
    query: prod/
```

Supports KV v1 and KV v2 with `VAULT_ADDR` / `VAULT_NAMESPACE` env fallbacks and token (`token` / `VAULT_TOKEN`) or AppRole (`role_id`/`secret_id` or `VAULT_ROLE_ID`/`VAULT_SECRET_ID`) authentication.

### Process Environment (`env`)

```yaml
vaults:
  local_env:
    provider: env
```

Available implicitly as `vault: env` (or explicitly configured under `vaults:`). Returns a single flat `Entry` containing current process environment variables; use `rules:` with explicit `include:` globs (for example, `include: ["AWS_*"]`) to select specific variables.

### OS Keyring (`keyring`)

```yaml
vaults:
  os_secrets:
    provider: keyring
    query: "OPENAI_API_KEY,ANTHROPIC_API_KEY"
```

Available implicitly as `vault: keyring` or configured explicitly with `provider: keyring` and `query:` key names. Non-enumerable OS keyring backends require explicit key names via `query:`. Internal cloakenv cache and provider master keys (`cache_token`, `cache_disk_token`, `cache-master-key`, `provider/*`, `cache/*`, `cache_v2/*`) are strictly isolated and blocked from flat entry lookups.

### Transparent Per-Vault Caching (`cache`)

```yaml
vaults:
  work:
    provider: keepass
    vault_path: ~/secrets/work.kdbx
    cache:
      enabled: true       # or shorthand: `cache: true` or `cache: "15m"`
      ttl: "15m"
      mode: "keyring"     # "keyring" (default) or "encrypted_disk"
```

---

## Pure Go Template Functions Reference

All template expressions compile with `.Option("missingkey=error")` and accept only registered functions validated statically by `config.Validate` / `cloakenv doctor`:

- **Tag & Fallback Helpers**:
  - `hasTag "prod" .tags` — Case-insensitive tag membership test (`[]string`, `[]any`, or comma-delimited string)
  - `default <fallback> <val...>` — Returns first non-empty value or fallback
  - `coalesce <val...>` — Returns first non-empty string representation
  - `list <items...>` — Constructs an `[]any` slice for helpers such as `exec`
- **Serialization & Formatting**:
  - `toEnv` / `toKv` — Formats a map (`map[string]any` or `map[string]string`) as sorted `KEY=VALUE` lines, skipping reserved metadata keys (`title`, `path`, `uuid`, `tags`, `group`, `vault`, `provider`, `meta`, `entries`, `attributes`, `original`, `output`)
  - `toJSON` / `toJson` / `json` — Serializes value to compact JSON
  - `fromJSON` / `fromJson` — Parses JSON string
  - `toYAML` / `toYaml` / `yaml` — Serializes value to YAML
  - `fromYAML` / `fromYaml` — Parses YAML string
- **Key & String Transforms**:
  - `upper`, `lower` — Uppercase / lowercase string
  - `env` — Formats key as `UPPER_SNAKE_CASE`
  - `snake` — Formats key as `lower_snake_case`
  - `kebab` — Formats key as `lower-kebab-case`
  - `keys` — Returns sorted key slice for a map (`map[string]any` or `map[string]string`)
  - `values` — Returns values ordered by sorted keys for a map
  - `join <sep> <slice>` — Joins string or any slices
  - `shquote` / `shellQuote` — POSIX single-quote escapes a string
- **External Command Execution**:
  - `exec <exe> [args...]` / `exec <slice>` — Executes an opt-in, allowlisted external binary directly with an argv slice (see [External command execution (`exec`)](#external-command-execution-exec))
- **Dynamic Template References**:
  - `resolveEnv <name>` — Lazily resolves a named `envs:` pipeline (`map[string]string`, post-rules)
  - `resolveVault <name> [query]` — Lazily fetches raw vault entries (`[]map[string]any`) with an optional pure `query` predicate
  - `resolveTemplate <name>` — Lazily renders a named `templates:` generator (`string`; see [Dynamic template references](#dynamic-template-references))

Unsupported template functions: `get`, `tryGet`, `entry`, `search`, `include`, `includeFile`, and `${...}` interpolation are not provided; templates cannot perform ad-hoc vault lookups or read arbitrary files.

---

## External command execution (`exec`)

`exec` allows templates to retrieve dynamic credentials from allowlisted external CLIs (such as `gh`, `op`, `aws`, or `gcloud`) without invoking a shell. It is **opt-in** and disabled by default (`exec.enabled: false`).

### Configuration

```yaml
exec:
  enabled: false            # opt-in; default false
  timeout: "5s"             # default 5s; maximum 60s
  max_output_bytes: 1048576 # default 1 MiB; maximum 16 MiB
  inherit_env: false        # default false (isolated environment)
  cwd: ""                   # optional working directory (~ expansion supported)
  env:
    PATH: "/usr/local/bin:/usr/bin:/bin"
    HOME: "/home/user"
  allow:
    - "gh"                  # bare name resolved via PATH
    - "/usr/bin/op"         # absolute path
  mask_output: true         # add stdout to MaskSecrets during run; default true
  allow_args:               # optional per-command argv prefixes
    gh:
      - ["auth", "token"]
    op:
      - ["read"]
```

### Usage Examples

```gotemplate
{{ exec "gh" "auth" "token" }}
{{ exec (list "gh" "auth" "token") }}
{{ exec .argv }}
{{ exec "op" "read" (printf "op://%s/%s" .vault .item) }}
```

- **Argv-only execution**: Every argument is evaluated by Go `text/template` and passed directly via `os/exec.CommandContext` without shell interpretation (`;`, `|`, `&`, `$(...)`, backticks, quotes, and newlines stay single literal argv elements). Trailing `\r\n` and `\n` are trimmed from stdout while preserving internal and leading whitespace; stdout is never re-evaluated as a template.
- **Allowed contexts**: `templates:` (`driver: template` inline `template:` and `path:` files), `rules:` `type: set` values, `autoload` inline `envs` values, and `autoload` templated `path:` values.
- **Disallowed contexts**: `query:` predicates, `pass` rules, `match` keys/values, and `set` keys are rejected during validation and runtime.
- **Environment isolation**: When `inherit_env: false` (default), the child receives only `PATH` (`/usr/local/bin:/usr/bin:/bin` on Unix), `HOME`, and `exec.env`. When `inherit_env: true`, parent variables are inherited while stripping `CLOAKENV_*` and internal token variables (`CACHE_TOKEN`, `CACHE_DISK_TOKEN`, `CACHE_MASTER_KEY`, `KEYRING_TOKEN`, `KEYRING_PASSWORD`, `KEYRING_PASS`).
- **Preview & validation behaviour**: `config.Validate` and `cloakenv doctor` validate policy and resolve allowlisted binary paths without executing them. `cloakenv inspect` and `cloakenv run --dry-run` never spawn commands; `exec` returns `<REDACTED:exec>` and records a warning (templates that parse stdout with `fromJSON` or `fromYAML` report a clear preview error instead of executing).
- **Security caveats & trade-offs**:
  - Binary resolution via `exec.LookPath` and symlink canonicalization rejects `exec.ErrDot` and relative paths, but remains subject to standard OS TOCTOU if allowlisted directories are writable by untrusted users.
  - `mask_output: true` (default) registers the full trimmed `exec` stdout string in the child stream masker (`MaskSecrets`) — extracted sub-values from JSON/YAML are masked when emitted as resolved env or template values — at the cost of potential over-masking if a binary returns common words; set `mask_output: false` to opt out.
  - Identical `(resolvedPath, args...)` calls are memoized per resolution session; audit logs record `exec://<basename>` with `SUCCESS`/`ERROR`/`DENIED` (including when disabled or rejected by policy/`allow_args`) and never record arguments or output.

---

## Dynamic template references

`resolveEnv`, `resolveVault`, and `resolveTemplate` allow templates, `set` rule values, and `autoload` inline env/`path:` templates to resolve named `envs:`, raw `vaults:`, and `templates:` on demand without eagerly loading unused resources.

### Configuration & Default-Deny Allowlist

Dynamic references are **opt-in** and disabled by default (`templating.dynamic_refs.enabled: false`). When enabled, each resource kind starts with an empty (deny-all) allowlist and permits only exact configured names or `"*"`:

```yaml
templating:
  dynamic_refs:
    enabled: false             # default-deny
    allow:
      envs: ["*"]              # exact env names or "*"
      templates: ["base_json"] # exact template names or "*"
      vaults: ["work", "env"]  # exact vault names (or "env"/"keyring") or "*"
    max_depth: 32              # default 32; configurable 1..128
```

- Unknown names and glob patterns other than `"*"` are rejected during `config.Validate`.
- Nested dynamically resolved templates remain subject to the same allowlist policy.
- `resolveVault` can read an allowlisted vault even if it is not listed in the calling template's static `vaults:`.

### Usage Examples

```gotemplate
{{ $app := resolveEnv "app_env" }}
{{ range $k, $v := $app }}{{ $k }}={{ $v }}{{ end }}

{{ $entries := resolveVault "work" `{{ hasTag "prod" .tags }}` }}
{{ resolveTemplate "base_json" }}
{{ resolveEnv .env_name }}
```

- `resolveEnv`: returns the post-rules `map[string]string` (same output as `EnvsBuilder.Build`).
- `resolveVault`: returns raw `[]map[string]any` entries without applying `envs:` or `templates:` rules; the optional `query` predicate must use pure functions only (`exec` and dynamic references are rejected).
- `resolveTemplate`: returns the rendered content string of a `templates:` entry (`template`, `json`, `yaml`, or `dotenv`).
- Dynamic names derived from template expressions (for example `{{ resolveEnv .env_name }}`) must evaluate to non-empty strings.

### Laziness, Memoization, Cycles & Observability

- **Lazy loading & `templates.*.path` timing**: Only referenced resources are resolved; `config.Load` normalizes `templates.*.path` without reading files from disk, and `TemplatesRenderer` reads `path:` lazily on first render (memoized per session). Consequently, a missing template file fails at render time (or during `config.Validate` / `cloakenv doctor`) rather than at `config.Load`. Static `vaults:` declared directly on a template remain eager because they populate `.entries`.
- **Per-session memoization**: Repeated calls within a single command/preview session reuse memoized results and non-cycle/depth errors without refetching, and secret-bearing session maps are cleared when the session ends.
- **Cycle & depth detection**: A per-session `ResolveStack` tracks `env:<name>`, `template:<name>`, and `vault:<name>` frames, rejecting self, multi-node, and cross-kind cycles (`resolution cycle detected: template "a" -> env "b" -> template "a"`) as well as recursion exceeding `max_depth` (`resolution depth exceeded (32) at ...`). Errors contain resource names only, never secret values.
- **Inspection & diagnostics**: `cloakenv inspect` resolves dynamic references in read-only preview mode, displays `ResolutionTrace` and `Via` source labels (e.g. `template "base_json"`), and redacts all values (`<REDACTED>`). `cloakenv doctor` prints the static reference graph for constant-name references, notes dynamic-name calls as runtime-checked, and warns on static cycles.

---

## Command Autoloading & Ephemeral File Delivery

`autoload:` binds shell commands executed via `cloakenv run -- <cmd>` to declarative `envs:` and `templates:`:

```yaml
autoload:
  - match: "^deploy\\s+(.*)$"
    command: "./scripts/deploy.sh \\1"
    envs:
      - prod_env
      - DEPLOY_ENV: "production"
    templates:
      - template: service_json
        env_path: SERVICE_CONFIG_PATH
        persist: false
```

- `envs[]` items accept named `envs:` keys or inline `KEY: VALUE` maps (values may reference earlier resolved variables via pure Go templates).
- `templates[]` deliveries support:
  - `env`: Export rendered content directly into an environment variable
  - `env_path`: Write rendered content to a secure `0600` file (preferring `/dev/shm` when `path` is omitted), export its path in the target variable, and zero + unlink on exit unless `persist: true`
  - `path`: Explicit destination path (supports templates, checked against symlinks and pre-existing files unless safe creation applies)

---

## Configuration Reference (`config.yaml`)

See [`examples/config.yaml`](examples/config.yaml) for a complete, validated configuration example covering `cache`, `keyring`, `audit`, `vaults`, `envs`, `templates`, and `autoload`.

---

## Headless & CI/CD Usage

1. Supply credentials via process environment (`vault: env` with `pass` `include:` globs) or Vault AppRole (`role_id`/`secret_id` or `VAULT_TOKEN`).
2. Bind CI deployment commands via `autoload:` and execute with `cloakenv run -- ./deploy.sh` (or `--dry-run` / `cloakenv inspect` in CI sanity checks).
3. Set `audit.enabled: true` when non-secret access telemetry (`jsonl` or `json`) is required.

---

## Development & Testing

### Common Makefile Targets

```bash
make build         # Compile binary to bin/cloakenv
make run           # Run application via go run .
make test          # Run tests with race detector (go test -v -race ./...)
make bench         # Run performance benchmarks
make fmt           # Format Go source code (go fmt ./...)
make vet           # Run Go static analysis (go vet ./...)
make lint          # Run static analysis with golangci-lint (golangci-lint run)
make test-all      # Run fmt, vet, test, and bench in sequence
make clean         # Remove build artifacts (bin/)
make install       # Install binary to $GOBIN or $GOPATH/bin
make uninstall     # Remove installed binary
make verify        # Run complete verification: build, vet, format check, race tests
make agents-check  # Run automated documentation & repository consistency checks
```

### Running Test Verification with Test Fixture

See [`testdata/README.md`](testdata/README.md) for KeePass fixture details (`testdata/testDB.kdbx`).

```bash
make verify lint agents-check
```

---

## License

MIT License. See [LICENSE](LICENSE) for details.
