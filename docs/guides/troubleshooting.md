# Guide: Troubleshooting & Diagnostics

Start every troubleshooting session with `cloakenv doctor --strict` and `cloakenv inspect`—both are read-only and never expose plaintext secrets.

---

## 1. `map has no entry for key` (Template Execution Failure)

**Symptom**:
```text
Secret resolution failed: ... map has no entry for key "URL"
```

**Cause**:
`cloakenv` compiles all Go `text/template` expressions with `.Option("missingkey=error")` so missing attributes fail loudly instead of rendering `<no value>`.

**Resolution**:
Use `index` with `default` for attributes that may be absent from the entry map (`default` alone only handles keys that exist with an empty/zero value):
```yaml
DATABASE_URL: 'postgres://{{ .UserName }}:{{ .password }}@{{ default "localhost" (index . "URL") }}:5432/app'
```
Or check `.output` if you are referencing a key produced by an earlier rule in the same entry.

---

## 2. Unsupported Vault Key Rejected (`config.Validate`)

**Symptom**:
```text
vault "work": unsupported key "include_fields" (use 'rules:' with 'type: pass' and 'include:' inside 'envs:' or 'templates:')
```

**Cause**:
Vaults are pure read-only retrievers. Filtering, mapping, formatting, and computed attributes belong in `rules:` inside `envs:` and `templates:`.

**Resolution**:
Move `include_fields`, `exclude_fields`, `mapping`, `key_format`, and `attributes` into `rules:` inside `envs:` or `templates:`. See [Unsupported Configuration Keys](../reference/config-schema.md#6-unsupported-configuration-keys) for the full key replacement table.

---

## 3. Linux Keyring / D-Bus Errors

**Symptom**:
`cloakenv auth login` or `keyring` lookup fails with `dbus` / `org.freedesktop.secrets` errors.

**Resolution**:
- Ensure a Secret Service daemon (`gnome-keyring-daemon`, `ksecretsservice`, or KeePassXC Secret Service) is running and unlocked.
- Verify `DBUS_SESSION_BUS_ADDRESS` is exported in your shell session.
- In headless environments (SSH without D-Bus, Docker, CI), use `VAULT_TOKEN` / AppRole, `vault: env`, or key-file-only KeePass (`key_file_env`).

---

## 4. Template Delivery File Errors (`WriteTemplateFile`)

**Symptom**:
- `refusing to overwrite pre-existing file "/path/to/file"`
- `refusing to write template through symlink "/path/to/dir"`

**Cause**:
`cloakenv` refuses to overwrite existing files or traverse symlinked directories/targets when materializing `path:` templates.

**Resolution**:
- Omit `path:` and use `env_path: MY_VAR` alone so `cloakenv` creates a fresh ephemeral file in `/dev/shm` or `os.TempDir()`.
- Or remove the stale target file / ensure the target path does not pass through a symlink.

---

## 5. Stale Ephemeral Files Reported by `cloakenv doctor`

**Symptom**:
```text
[WARN] Stale ephemeral file found: /dev/shm/cloakenv-ephemeral-12345 (from an aborted run; remove manually if no cloakenv process is active)
```

**Cause**:
A previous `cloakenv run` process was terminated with `SIGKILL` (`kill -9`) or crashed before its exit cleanup could run.

**Resolution**:
Verify no `cloakenv` process is currently using the file, then remove it:
```bash
rm -f /dev/shm/cloakenv-ephemeral-*
```

---

## 6. Ambiguous `inspect <name>` Target

**Symptom**:
```text
Ambiguous inspect target "app" exists in both envs and templates; specify 'inspect env app' or 'inspect template app'
```

**Resolution**:
Specify the explicit kind:
```bash
cloakenv inspect env app
cloakenv inspect template app
```

---

## 7. `exec` Disabled, Denied, or Preview Parsing Error

**Symptoms**:
- `exec is disabled (set exec.enabled: true to allow)`
- `exec "foo" is not in exec.allow` / `arguments do not match allow_args policy` / `exec.ErrDot`
- `fromJSON failed in preview mode: cannot parse <REDACTED:exec> sentinel`

**Resolution**:
- Enable `exec.enabled: true` and add the bare binary name or absolute path to `exec.allow` (plus matching `allow_args` prefixes if configured). Never reference relative paths (e.g., `./bin/tool`).
- Run `cloakenv doctor --strict` to verify binary resolution without executing.
- Templates that pass `exec` stdout into `fromJSON`/`fromYAML` cannot parse `<REDACTED:exec>` during `inspect` or `run --dry-run`; this is expected because preview modes never execute external commands.

---

## 8. Dynamic Template Reference Errors (`resolveEnv`, `resolveVault`, `resolveTemplate`)

**Symptoms**:
- `dynamic template references are disabled (set templating.dynamic_refs.enabled: true to allow)`
- `resolveEnv: env "foo" is not in templating.dynamic_refs.allow.envs`
- `resolution cycle detected: template "a" -> env "b" -> template "a"`
- `resolution depth exceeded (32) at ...`
- Missing template file error occurring at render time instead of startup

**Resolution**:
- Set `templating.dynamic_refs.enabled: true` and explicitly list allowed resource names (or `"*"` as an explicit opt-in) under `templating.dynamic_refs.allow.{envs,templates,vaults}`.
- Break cyclic references reported by `cloakenv doctor` (or raise `templating.dynamic_refs.max_depth` up to `128` for deep acyclic chains).
- Because `templates.*.path` is loaded lazily on first render, run `cloakenv doctor` or `config.Validate` to catch missing/empty template files before execution.
