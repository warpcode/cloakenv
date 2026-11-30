# ADR-0005: Lazy Dynamic Template References, Per-Session Memoization, and Cycle Detection

| Metadata | Details |
|---|---|
| **Status** | Accepted |
| **Date** | 2026-11-29 |
| **Deciders** | warpcode |
| **Updates** | [ADR-0003](0003-declarative-envs-templates-and-zero-leak-cli.md), [ADR-0004](0004-secure-exec-template-function.md) |
| **Reversibility** | Two-way |

---

## 1. Context and Problem Statement

Templates in `cloakenv` previously received only the static sources declared directly on that template (`vaults:` or `from_env:`). Composing a template from another named `env`, rendering another named `template`, or pulling raw entries from an allowlisted vault on demand required duplicating source blocks. Additionally, `config.Load` eagerly read every `templates.*.path` file into memory at startup even when a command never rendered those templates.

Introducing dynamic composition requires solving three constraints together:
1. **Lazy on-demand resolution**: Never unlock or fetch unreferenced vaults, envs, templates, or template files.
2. **Per-session memoization**: Avoid repeated vault queries or template renders within a single execution without retaining secrets in a global cross-run cache.
3. **Bounded, cycle-safe, policy-gated execution**: Enforce a default-deny allowlist, keep `query:` predicates pure, detect direct and cross-kind recursion cycles, and keep errors and traces strictly secret-free.

---

## 2. Decision Drivers

- **P0 (Default-Deny Security Boundary)**: Dynamic template references are opt-in (`templating.dynamic_refs.enabled: false` by default) and enforce per-kind exact-name allowlists (or explicit `"*"` opt-in) across nested calls.
- **P0 (Zero Secret Leakage & Pure Queries)**: Errors, resolution traces, `inspect`, and `doctor` reports contain resource names, queries, and metadata only—never secret values. `query:` predicates cannot invoke `exec` or dynamic references.
- **P1 (Lazy I/O & Per-Session Memoization)**: Defer `templates.*.path` reads from `config.Load` to first render, resolve dynamic references strictly when called, memoize results and errors per `TemplateSession`, and clear secret-bearing session maps on exit.
- **P1 (Cycle & Depth Safety)**: Track active frames on `TemplateSession` with O(1) cycle detection and configurable bounded depth (default `32`, max `128`) across `env`, `template`, and `vault` nodes.

---

## 3. Decision Outcome

### 3.1 Typed Dynamic Reference Helpers
Register three typed template functions in both `ruleTemplateFuncs()` and `config.StandardTemplateFuncs()`:
- `resolveEnv <name>`: Resolves a named `envs:` pipeline and returns its post-rules `map[string]string`.
- `resolveVault <name> [query]`: Fetches raw entries (`[]map[string]any`) from an allowlisted vault without applying `envs:` or `templates:` rules, optionally filtered by a pure Go `text/template` boolean `query` predicate and deterministically sorted by `Path`, `Title`, and `UUID`.
- `resolveTemplate <name>`: Renders a named `templates:` generator (`template`, `json`, `yaml`, or `dotenv`) and returns its rendered string.

Names may be computed dynamically via template expressions; empty or non-string names are rejected. `resolveVault` uses exact vault names (supporting implicit `env` and `keyring` vaults when allowlisted) and does not support globs or parameterized template arguments in v1.

### 3.2 Lazy `templates.*.path` Loading
`config.Load` normalizes (`~/` expansion, config-directory anchoring, and `filepath.Clean`) `templates.*.path` without reading files from disk. `TemplatesRenderer.RenderDetailed` reads `path:` lazily on first render and memoizes file contents per session, while `config.Validate` and `cloakenv doctor` continue reading paths for static syntax and existence checks. Missing template files therefore fail at render time (or `validate`/`doctor`) rather than during `config.Load`.

### 3.3 `ResolveStack`, Per-Session Memoization, and Scrubbing
`TemplateSession` owns:
- `ResolveStack`: Tracks active `env:<name>`, `template:<name>`, and `vault:<name>` frames with an `inStack` map for O(1) self, multi-hop, and cross-kind cycle detection (`resolution cycle detected: template "a" -> env "b" -> template "a"`) and depth enforcement (`resolution depth exceeded (32) at ...`).
- Per-session memoization: Caches resolved envs, vault queries, raw vault fetches, rendered templates, and template file reads (including non-cycle/depth errors) for the lifetime of a single `TemplateSession`, returning defensive clones so callers cannot mutate cached maps. `TemplateSession.Close()` clears all session memo maps when the resolution completes.
- Separate public calls create separate `TemplateSession` instances with isolated stacks and caches.

### 3.4 Policy Configuration, Purity, and Observability
- `templating.dynamic_refs` configures `enabled` (must be YAML `bool`, default `false`), `allow.{envs,templates,vaults}` (exact configured names or `"*"`, rejecting globs and unknown names at `config.Validate`), and `max_depth` (`1..128`, default `32`).
- **Threat-model note on `allow.vaults: ["*"]`**: Setting `allow.vaults: ["*"]` is an explicit opt-in that permits any template to read raw entries from any configured vault (including built-in `env` and `keyring`), regardless of the caller's static `vaults:` scoping. Prefer explicit vault names in `allow.vaults` wherever possible.
- `EvaluateQueryPredicate`, `pass`, `match`, and `set` key evaluation reject `exec`, `resolveEnv`, `resolveVault`, and `resolveTemplate`.
- `EnvBuildResult`, `TemplateRenderResult`, and `CommandEnvDetails` record `ResolutionTrace` (`{Kind, Name, Query, Depth, Via}`) and include dynamically resolved vault entries in `Sources` with `Via` attribution (for example `template "base_json"`). `cloakenv inspect` displays the trace and `Via` labels while keeping all secret values `<REDACTED>`.
- `cloakenv doctor` reports the static reference graph for constant-name references, notes dynamic-name references as runtime-checked, warns on static cycles, and flags missing template paths.

---

## 4. Consequences

- Configurations with unused vaults, envs, templates, or missing unused template files load cleanly and pay zero I/O or unlock cost for unreferenced resources.
- Template authors can compose environments, templates, and raw vault lookups declaratively without sacrificing static policy governance, cycle safety, or redacted auditability.
