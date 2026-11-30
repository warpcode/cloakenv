# Configuration Schema Reference (`config.yaml`)

By default, `cloakenv` loads `~/.config/cloakenv/config.yaml`. Override this path with the global `-c <path>` flag.

---

## Path Resolution Rules

- Leading `~/` expands to the current user's home directory (`os.UserHomeDir`).
- Relative paths (in `vault_path`, `key_file`, `audit.log_path`, and `templates.<name>.path`) are resolved relative to the directory containing `config.yaml`, then cleaned with `filepath.Clean`.

---

## Top-Level Sections

| Key | Type | Description |
|---|---|---|
| `cache` | `CacheConfig` | Top-level cache settings (`default_ttl`; parsed in config, while per-vault `cache: true` currently defaults to `1h`). |
| `keyring` | `KeyringConfig` | OS keyring namespace (`prefix`, `isolate`). |
| `audit` | `AuditConfig` | Non-secret structured access logging (`enabled`, `log_path`, `format`). |
| `exec` | `ExecConfig` | Opt-in allowlisted external command policy (`enabled`, `timeout`, `max_output_bytes`, `inherit_env`, `cwd`, `env`, `allow`, `mask_output`, `allow_args`). |
| `templating` | `TemplatingConfig` | Template resolution policy (`dynamic_refs`: `enabled`, `allow.{envs,templates,vaults}`, `max_depth`). |
| `vaults` | `map[string]VaultConfig` | Named read-only secret backends (`keepass`, `pass`, `vault`, `env`, `keyring`). |
| `envs` | `map[string][]VaultSourceConfig` | Named flat environment variable pipelines. |
| `templates` | `map[string]TemplateConfig` | Named template/artifact generators (`template`, `json`, `yaml`, `dotenv`). |
| `autoload` | `[]AutoloadRule` | Command-to-env/template bindings for `cloakenv run`. |

---

## 1. `cache`, `keyring`, and `audit`

```yaml
cache:
  default_ttl: "10m"     # Go duration string (e.g., "30s", "15m", "1h"); per-vault cache: true defaults to "1h"

keyring:
  prefix: "cloakenv"     # Default: "cloakenv"
  isolate: false         # If true, appends 10-char SHA-256 of non-default `-c` config path

audit:
  enabled: false         # Default: false
  log_path: "~/.config/cloakenv/audit.jsonl"
  format: "jsonl"        # "jsonl" (default) or "json"

exec:
  enabled: false         # Opt-in; default: false
  timeout: "5s"          # Default: 5s; maximum: 60s
  max_output_bytes: 1048576  # Default: 1 MiB; maximum: 16 MiB
  inherit_env: false     # Default: false
  cwd: ""                # Optional working directory (~ expansion supported)
  env: {}                # Explicit child environment overrides
  allow: []              # Required non-empty list of bare names or absolute paths when enabled
  mask_output: true      # Default: true (register stdout in MaskSecrets)
  allow_args: {}         # Optional per-command argv prefixes: map[string][][]string

templating:
  dynamic_refs:
    enabled: false       # Opt-in; default: false (default-deny)
    allow:
      envs: []           # Exact configured env names or ["*"]
      templates: []      # Exact configured template names or ["*"]
      vaults: []         # Exact configured vault names ("env", "keyring", or vaults:*) or ["*"]
    max_depth: 32        # Default: 32; range: 1..128
```

---

## 2. `vaults.<name>` (`VaultConfig`)

| Field | Type | Providers | Description |
|---|---|---|---|
| `provider` | `string` | All | Required: `"keepass"`, `"pass"`, `"vault"`, `"env"`, or `"keyring"`. |
| `vault_path` | `string` | `keepass`, `pass` | Path to `.kdbx` file or password store directory. |
| `key_file` | `string` | `keepass` | Optional path to `.key` / `.keyx` / raw key file. |
| `key_file_env` | `string` | `keepass` | Env var holding a key file path (overrides `key_file` when non-empty). |
| `resolve_references` | `bool` | `keepass` | Expand KeePass `{REF:...}` and `{TITLE}`/`{PASSWORD}` placeholders (`false` default). |
| `address` | `string` | `vault` | Vault server URL (or `VAULT_ADDR`). |
| `mount_path` | `string` | `vault` | KV secrets engine mount path (optional; defaults to empty, using the first path segment as mount in KV v2). |
| `engine_version` | `int` | `vault` | `1` or `2` (default `2`). |
| `namespace` | `string` | `vault` | Vault Enterprise namespace (or `VAULT_NAMESPACE`). |
| `token` | `string` | `vault` | Vault token (or `VAULT_TOKEN`). |
| `role_id` | `string` | `vault` | AppRole `role_id` (must pair with `secret_id`). |
| `secret_id` | `string` | `vault` | AppRole `secret_id` (must pair with `role_id`). |
| `query` | `string` | `keepass`, `pass`, `vault`, `keyring` | Provider-native scope (path prefix, or comma-separated keys for `keyring`). |
| `cache` | `VaultCacheConfig` / `bool` / `string` | All | `true`, `"15m"`, or `{ enabled: bool, ttl: string, mode: "keyring"|"encrypted_disk" }`. |

---

## 3. `envs.<name>[]` & `templates.<name>.vaults[]` (`VaultSourceConfig`)

| Field | Type | Required | Description |
|---|---|---|---|
| `vault` | `string` | Yes | Vault name from `vaults:`, or built-in `"env"` / `"keyring"`. |
| `query` | `string` | No | Go `text/template` boolean predicate (`trimmed output == "true"`). |
| `rules` | `[]RuleConfig` | No | Ordered rules (`pass`, `match`, `set`). Defaults to a single `type: pass`. |

### `RuleConfig`
| Field | Rule Type | Description |
|---|---|---|
| `type` | All | Required: `"pass"`, `"match"`, or `"set"`. |
| `include` | `pass` | `[]string` glob patterns (`path.Match`). Defaults to `["*"]`. |
| `exclude` | `pass` | `[]string` glob patterns (overrides `include`). |
| `key_format` | `pass` | `"env"`, `"snake"`, `"kebab"`, or `"none"`. |
| `match` | `match` | Key regex pattern. |
| `value_match` | `match` | Serialized value regex pattern. |
| `key` | `match` | Required target key expression (`$1`..`$N` / Go template). |
| `value` | `match` | Optional target value expression (`$1`..`$N` / Go template). |
| `values` | `set` | `map[string]string` of templated keys to templated values. |

---

## 4. `templates.<name>` (`TemplateConfig`)

| Field | Type | Description |
|---|---|---|
| `driver` | `string` | `"template"` (default), `"json"`, `"yaml"`, or `"dotenv"`. |
| `template` | `string` | Inline Go `text/template` (`driver: template` only; mutually exclusive with `path`). |
| `path` | `string` | Path to Go `text/template` file (`driver: template` only; mutually exclusive with `template`). Normalized at `config.Load` and read lazily on first render (validated eagerly by `config.Validate` and `cloakenv doctor`). |
| `from_env` | `string` | Name of an `envs:` entry to seed (`driver: dotenv` only). |
| `vaults` | `[]VaultSourceConfig` | Vault sources producing `.entries` (`[]map[string]string`). |

---

## 5. `autoload[]` (`AutoloadRule`)

| Field | Type | Description |
|---|---|---|
| `match` | `string` | Required regex, command prefix, basename, or `*` wildcard glob. |
| `command` | `string` | Optional command replacement with `\1`/`$1`/`${name}` capture groups. |
| `envs` | `[]AutoloadEnvItem` | Ordered list of named `envs:` strings or inline `map[string]string`. |
| `templates` | `[]AutoloadTemplateConfig` | List of `{ template, env, env_path, path, persist }`. |

---

## 6. Unsupported Configuration Keys

`vaults:` blocks accept only read-only backend retrieval options. Transformation and projection belong in `envs:` and `templates:`. `config.Validate` and `cloakenv doctor` reject the following unsupported `vaults:` keys with replacement hints:

| Unsupported `vaults:` Key | Replacement in `envs:` / `templates:` |
|---|---|
| `include_fields` | `rules: [{ type: pass, include: [...] }]` |
| `exclude_fields` | `rules: [{ type: pass, exclude: [...] }]` |
| `key_format` | `rules: [{ type: pass, key_format: env \| snake \| kebab \| none }]` |
| `mapping` | `rules: [{ type: match, match: ..., key: ..., value: ... }]` |
| `attributes` | `rules: [{ type: set, values: { ... } }]` |
| `resolve_values` | `rules:` with Go `text/template` expressions |
| `searchable` | `query: '{{ ... }}'` inside `envs:` or `templates:` |
| `source_vaults` | Multiple source items listed directly under `envs:<name>[]` or `templates:<name>.vaults[]` |
| `entities`, `single_entity`, `entity_name`, `entities_root_key` | Not supported; use supported secret backends with `envs:` / `templates:` |

See [`examples/config.yaml`](../../examples/config.yaml) for a complete, validated example file.
