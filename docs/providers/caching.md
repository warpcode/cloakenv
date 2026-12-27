# Transparent Per-Vault Caching (`cache`)

Opening KeePass databases (Argon2 KDF) or querying remote HashiCorp Vault servers on every CLI invocation can add noticeable latency. `cloakenv` provides opt-in, per-vault retrieval caching with zero plaintext disk persistence.

---

## Configuration

### Default TTL
When a vault enables caching with `cache: true` (without specifying a `ttl`), `cloakenv` defaults to `1h` (`time.Hour`) and `mode: "keyring"`. (The top-level `cache.default_ttl` key is accepted in `config.yaml`, but per-vault `cache: true` currently uses the built-in `1h` default unless `ttl:` or a duration shorthand such as `cache: "15m"` is set on the vault.)

### Per-Vault Shorthand & Full Mapping
`cache:` on any vault accepts three forms:

```yaml
vaults:
  # 1. Boolean shorthand (uses default 1h TTL and mode: "keyring")
  work_bool:
    provider: keepass
    vault_path: ~/secrets/work.kdbx
    cache: true

  # 2. Duration string shorthand (enables cache with custom TTL and mode: "keyring")
  work_ttl:
    provider: pass
    vault_path: ~/.password-store
    cache: "15m"

  # 3. Full mapping
  work_full:
    provider: vault
    address: https://vault.example.com:8200
    cache:
      enabled: true
      ttl: "15m"
      mode: "encrypted_disk"   # "keyring" (default) or "encrypted_disk"
```

---

## Storage Modes

| Mode | Storage Location | Encryption & Key Management | Disk Footprint |
|---|---|---|---|
| **`keyring`** (default) | OS Keyring service `<prefix>_vault_cache`, account `cache_v2/<sha256(vaultName + ":" + location)>` | Managed by OS Keychain / Secret Service / Credential Manager | **Zero** disk files |
| **`encrypted_disk`** | `<UserCacheDir>/<prefix>/vaults/<vault_hash>/<entry_hash>` (typically `~/.cache/cloakenv/vaults/...`) | **AES-256-GCM** using a 32-byte random master key stored in OS keyring (`cache_disk_token`). Files created with `0600` inside `0700` dirs. | Encrypted blobs only |

### Binary Layout, Lazy Init & Scrubbing
- When caching is enabled on a vault, backend initialization (for example, unlocking KeePass or contacting Vault) is deferred lazily until a cache miss.
- Both storage modes encode a 16-byte header (`[8-byte big-endian write timestamp][8-byte big-endian TTL]`) followed by the cached payload (`keyring` stores this hex-encoded in the OS keyring; `encrypted_disk` wraps it in `[12-byte GCM nonce][AES-256-GCM ciphertext + auth tag]`).
- Intermediate plaintext buffers are scrubbed in memory using `utils.ZeroBytes`.
- Expired entries are automatically deleted (and zero-overwritten on disk) on read.

---

## Managing the Cache

### Prune Expired Entries
Remove expired cache entries from the standalone cache directory (`<UserCacheDir>/<prefix>`) and `encrypted_disk` per-vault caches (malformed/un-decryptable vault cache files are also removed). Because OS keyring backends do not support enumeration, expired `keyring` cache entries are shredded on read rather than by `cache prune`:
```bash
cloakenv cache prune
```

### Clear All Cached Entries
Purge all cached entries from the standalone cache directory and across all configured vaults with caching enabled (`keyring.DeleteAll` on `<prefix>_vault_cache` for `keyring` mode; zero-overwrite and unlink for `encrypted_disk` mode):
```bash
cloakenv cache clear
```

### Verify Cache Directory Permissions
`cloakenv doctor` checks that `<UserCacheDir>/<prefix>` has `0700` permissions and flags any discrepancies.
