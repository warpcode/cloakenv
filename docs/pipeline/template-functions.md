# Pure Go Template Functions Reference

All template expressions in `query:`, `rules:`, `templates:`, and `autoload:` execute via Go's standard library `text/template` with `.Option("missingkey=error")` and a curated `FuncMap`.

> [!IMPORTANT]
> Unsupported functions (`get`, `tryGet`, `entry`, `search`, `include`, `includeFile`) and `${...}` interpolation are not provided. External command execution is exclusively available through the opt-in, allowlisted [`exec`](../../README.md#external-command-execution-exec) function, and dynamic resource composition is exclusively available through the opt-in, allowlisted [`resolveEnv`, `resolveVault`, and `resolveTemplate`](../../README.md#dynamic-template-references) functions in allowed contexts (`templates:`, `set` values, and `autoload` inline env/`path:` templates). All four are rejected in `query:`, `pass`, `match` key/value, and `set` key contexts.

---

## Tag & Conditional Helpers

| Function | Signature | Description & Example |
|---|---|---|
| `hasTag` | `hasTag <tag> <tags>` | Case-insensitive membership check against `[]string`, `[]any`, or comma-delimited string.<br>`{{ hasTag "prod" .tags }}` |
| `default` | `default <fallback> <val...>` | Returns the first non-empty value in `<val...>`, or `<fallback>` if all are nil/zero/empty.<br>`{{ default "localhost" (index . "URL") }}` |
| `coalesce` | `coalesce <val...>` | Returns the first non-empty string representation from `<val...>`, or `""`.<br>`{{ coalesce (index . "CUSTOM_HOST") (index . "URL") "127.0.0.1" }}` |

*(Go built-in functions `eq`, `ne`, `lt`, `le`, `gt`, `ge`, `and`, `or`, `not`, `index`, `len`, `printf` are also available.)*

---

## Serialization & Parsing Helpers

| Function | Aliases | Description & Example |
|---|---|---|
| `toEnv` | `toKv` | Formats a `map[string]any` or `map[string]string` as sorted `KEY=VALUE` lines, skipping reserved metadata keys (`title`, `path`, `uuid`, `tags`, `group`, `vault`, `provider`, `meta`, `entries`, `attributes`, `original`, `output`).<br>`{{ . \| toEnv }}` |
| `toJSON` | `toJson`, `json` | Serializes any value to compact JSON.<br>`{{ .entries \| toJSON }}` |
| `fromJSON` | `fromJson` | Parses a JSON string into Go values (`map[string]any`, `[]any`, etc.).<br>`{{ $cfg := fromJSON .raw_json }}{{ $cfg.host }}` |
| `toYAML` | `toYaml`, `yaml` | Serializes any value to YAML.<br>`{{ .entries \| toYAML }}` |
| `fromYAML` | `fromYaml` | Parses a YAML string into Go values.<br>`{{ $y := fromYAML .raw_yaml }}{{ $y.endpoint }}` |

---

## Key & String Formatting Helpers

| Function | Description & Example |
|---|---|
| `upper` | Converts string to uppercase (`strings.ToUpper`).<br>`{{ .env \| upper }}` |
| `lower` | Converts string to lowercase (`strings.ToLower`).<br>`{{ .region \| lower }}` |
| `env` | Formats identifier as `UPPER_SNAKE_CASE`.<br>`{{ .title \| env }}_API_KEY` |
| `snake` | Formats identifier as `lower_snake_case`.<br>`{{ .title \| snake }}` |
| `kebab` | Formats identifier as `lower-kebab-case`.<br>`{{ .title \| kebab }}` |
| `shquote` *(alias `shellQuote`)* | Escapes a string in POSIX single quotes (`'...'` with internal `'` escaped as `'\''`).<br>`TOKEN={{ .password \| shquote }}` |

---

## Map & Slice Helpers

| Function | Signature | Description & Example |
|---|---|---|
| `keys` | `keys <map>` | Returns sorted `[]string` of keys from `map[string]any` or `map[string]string`. |
| `values` | `values <map>` | Returns `[]any` of values ordered by sorted keys. |
| `join` | `join <sep> <slice>` | Joins a `[]string` or `[]any` with `<sep>`.<br>`{{ join "," .tags }}` |
| `list` | `list <items...>` | Constructs a `[]any` slice from its arguments.<br>`{{ exec (list "gh" "auth" "token") }}` |

---

## External Command Execution

| Function | Signature | Description & Example |
|---|---|---|
| `exec` | `exec <exe> [args...]` / `exec <slice>` | Executes an allowlisted binary directly with an argv slice (no shell) when `exec.enabled: true`, returning trimmed stdout (`\r\n`/`\n` stripped; never re-templated). Rejects `nil`, NUL bytes, and composite arg types. Preview modes (`inspect`, `run --dry-run`) return `<REDACTED:exec>` without executing.<br>`{{ exec "gh" "auth" "token" }}` |

---

## Dynamic Template References

| Function | Signature | Description & Example |
|---|---|---|
| `resolveEnv` | `resolveEnv <name>` | Lazily resolves a named `envs:` pipeline and returns its post-rules `map[string]string`. Requires `templating.dynamic_refs.enabled: true` and allowlisting in `allow.envs`.<br>``{{ $e := resolveEnv "app_env" }}{{ $e.API_KEY }}`` |
| `resolveVault` | `resolveVault <name> [query]` | Lazily fetches raw `[]map[string]any` entries sorted by `(path, title, uuid)` from an allowlisted vault (no `envs:` or `templates:` rules applied), optionally filtered by a pure Go `text/template` boolean `query` (rejects `exec` and resolvers).<br>``{{ resolveVault "work" `{{ hasTag "prod" .tags }}` }}`` |
| `resolveTemplate` | `resolveTemplate <name>` | Lazily renders a named `templates:` generator (`template`, `json`, `yaml`, or `dotenv`) and returns its string output. Requires allowlisting in `allow.templates`.<br>`{{ resolveTemplate "base_json" }}` |
