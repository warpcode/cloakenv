# Technical Plans & Specifications

## Completed Plans

| Plan | Status | Summary |
|---|---|---|
| [2026-11-17-declarative-envs-templates-pipeline](2026-11-17-declarative-envs-templates-pipeline.md) | Completed | Pure retrieval vaults, ordered `rules:` (`pass`/`match`/`set`), separated `envs:`/`templates:` pipelines, and zero-leak CLI |
| [2026-11-04-cross-vault-sync-and-caching](2026-11-04-cross-vault-sync-and-caching.md) | Completed *(sync removed by ADR-0003)* | Unidirectional cross-vault synchronization (`cloakenv sync`, later removed) and transparent secure retrieval caching |

## Archived Plans

| Plan | Status | Summary |
|---|---|---|
| [2026-10-24-template-and-merge-consolidation](archive/2026-10-24-template-and-merge-consolidation.md) | Completed *(superseded by ADR-0003)* | Unified Go `text/template` engine, per-entry vault attributes, and composed `custom_vault` entities (later replaced by `envs:`/`templates:`) |
